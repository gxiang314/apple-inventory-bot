package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// pollFixture is a fake Bot API that answers getUpdates from a script, one
// batch per call, then blocks so the loop has nothing more to do.
type pollFixture struct {
	mu       sync.Mutex
	batches  [][]string // raw update JSON, one batch per getUpdates call
	calls    int
	offsets  []string // the offset each getUpdates call asked for
	deleted  bool     // whether deleteWebhook was called
	released chan struct{}
}

func (f *pollFixture) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))

		switch {
		case strings.HasSuffix(r.URL.Path, "/deleteWebhook"):
			f.mu.Lock()
			f.deleted = true
			f.mu.Unlock()
			io.WriteString(w, `{"ok":true,"result":true}`)
			return

		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			f.mu.Lock()
			n := f.calls
			f.calls++
			f.offsets = append(f.offsets, form.Get("offset"))
			var batch []string
			if n < len(f.batches) {
				batch = f.batches[n]
			}
			f.mu.Unlock()

			if batch == nil {
				// Script exhausted: hold like a real long poll until the test
				// cancels, so the loop cannot spin.
				<-r.Context().Done()
				return
			}
			io.WriteString(w, `{"ok":true,"result":[`+strings.Join(batch, ",")+`]}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}
}

func (f *pollFixture) snapshot() (calls int, offsets []string, deleted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]string(nil), f.offsets...), f.deleted
}

func msgUpdate(id int64, text string) string {
	return `{"update_id":` + strconv.FormatInt(id, 10) + `,"message":{"from":{"id":7},"text":"` + text + `"}}`
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// countOf is how many times want appears in got.
func countOf(got []string, want string) int {
	n := 0
	for _, g := range got {
		if g == want {
			n++
		}
	}
	return n
}

// runPoll starts Poll and returns a stop function plus the delivered updates.
func runPoll(t *testing.T, f *pollFixture) (*[]string, func()) {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	tg := newTestTelegram(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())

	var mu sync.Mutex
	var got []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tg.Poll(ctx, discardLogger(), func(_ context.Context, raw json.RawMessage) {
			var u struct {
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
			}
			_ = json.Unmarshal(raw, &u)
			mu.Lock()
			got = append(got, u.Message.Text)
			mu.Unlock()
		})
	}()

	stop := func() {
		cancel()
		<-done
		srv.Close()
	}
	// Let the loop reach a blocking poll before the test inspects anything.
	waitFor(t, func() bool {
		calls, _, _ := f.snapshot()
		return calls >= len(f.batches)+1
	})
	mu.Lock()
	defer mu.Unlock()
	out := append([]string(nil), got...)
	return &out, stop
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before the deadline")
}

func TestPoll(t *testing.T) {
	t.Run("Given queued updates, When polling runs, Then each is handed to the handler", func(t *testing.T) {
		// Given a backlog drain that finds nothing, then one real update
		f := &pollFixture{batches: [][]string{
			{}, // drainPending: nothing queued
			{msgUpdate(1, "/status")},
		}}

		// When polling runs
		got, stop := runPoll(t, f)
		defer stop()

		// Then the update reached the handler
		if len(*got) != 1 || (*got)[0] != "/status" {
			t.Errorf("delivered %v, want [/status]", *got)
		}
	})

	t.Run("Given an update was handled, When the next poll is made, Then it acknowledges by advancing the offset", func(t *testing.T) {
		// Given one update in the first batch
		f := &pollFixture{batches: [][]string{
			{},
			{msgUpdate(5, "/help")},
		}}

		// When polling runs
		_, stop := runPoll(t, f)
		defer stop()

		// Then the following poll asks from update_id+1, which is what deletes
		// it server-side. Without this the same command replays forever.
		_, offsets, _ := f.snapshot()
		if len(offsets) < 3 || offsets[2] != "6" {
			t.Errorf("offsets = %v, want the third to be 6", offsets)
		}
	})

	t.Run("Given a backlog queued while offline, When polling starts, Then it is skipped rather than replayed", func(t *testing.T) {
		// Given two commands already waiting at startup
		f := &pollFixture{batches: [][]string{
			{msgUpdate(3, "/watch clear"), msgUpdate(4, "/watch clear")},
		}}

		// When polling runs
		got, stop := runPoll(t, f)
		defer stop()

		// Then nothing from the backlog was executed: a week-old /watch clear
		// replayed on boot is a surprise the owner cannot undo.
		if len(*got) != 0 {
			t.Errorf("backlog was replayed: %v", *got)
		}
		// And the first real poll starts past it
		_, offsets, _ := f.snapshot()
		if len(offsets) < 2 || offsets[1] != "5" {
			t.Errorf("offsets = %v, want the second to be 5", offsets)
		}
	})

	t.Run("Given a webhook may still be registered, When polling starts, Then it is cleared first", func(t *testing.T) {
		// Given a bot that previously ran with a webhook
		f := &pollFixture{batches: [][]string{{}}}

		// When polling runs
		_, stop := runPoll(t, f)
		defer stop()

		// Then the webhook was deleted: Telegram answers getUpdates with 409
		// for as long as one is registered.
		if _, _, deleted := f.snapshot(); !deleted {
			t.Error("a registered webhook would make every poll fail with 409")
		}
	})

	t.Run("Given an update whose id cannot be read, When polling runs, Then it is acknowledged instead of replayed forever", func(t *testing.T) {
		// Given a batch carrying a malformed update_id ahead of a real command.
		// Without acknowledgement the offset stalls, Telegram redelivers the
		// same batch, and every command in it runs again on every pass.
		f := &pollFixture{batches: [][]string{
			{},
			{`{"update_id":"not-a-number","message":{"from":{"id":7},"text":"/watch clear"}}`,
				msgUpdate(9, "/status")},
		}}

		// When polling runs
		got, stop := runPoll(t, f)
		defer stop()

		// Then the readable command ran exactly once, not in a loop
		if n := countOf(*got, "/status"); n != 1 {
			t.Errorf("/status ran %d times, want exactly 1", n)
		}
		// And the next poll asks past the whole batch
		_, offsets, _ := f.snapshot()
		if len(offsets) < 3 || offsets[2] != "10" {
			t.Errorf("offsets = %v, want the third to be 10", offsets)
		}
	})

	t.Run("Given a remote that repeats an update already handled, When polling runs, Then it is not executed twice", func(t *testing.T) {
		// Given a server that hands back the same update again after it was
		// acknowledged — the shape that previously re-ran a rule-mutating
		// command thousands of times a second
		f := &pollFixture{batches: [][]string{
			{},
			{msgUpdate(500, "/watch clear")},
			{msgUpdate(500, "/watch clear")},
		}}

		// When polling runs
		got, stop := runPoll(t, f)
		defer stop()

		// Then the command ran once, no matter how often it was delivered
		if n := countOf(*got, "/watch clear"); n != 1 {
			t.Errorf("/watch clear ran %d times, want exactly 1", n)
		}
	})

	t.Run("Given an update_id at the integer ceiling, When polling runs, Then it cannot reopen an already-handled command", func(t *testing.T) {
		// Given a handled command, then a batch that pairs the largest possible
		// id with a redelivery of it. Naively acknowledging MaxInt64 wraps the
		// offset negative, after which nothing counts as already handled and
		// every redelivery replays a rule-mutating command.
		f := &pollFixture{batches: [][]string{
			{},
			{msgUpdate(7, "/watch clear")},
			{`{"update_id":9223372036854775807,"message":{"from":{"id":7},"text":"x"}}`,
				msgUpdate(7, "/watch clear")},
		}}

		// When polling runs
		got, stop := runPoll(t, f)
		defer stop()

		// Then the command still ran exactly once
		if n := countOf(*got, "/watch clear"); n != 1 {
			t.Errorf("/watch clear ran %d times, want exactly 1", n)
		}
	})

	t.Run("Given a batch of unreadable ids at a realistic update_id, When polling runs, Then it does not spin", func(t *testing.T) {
		// Given a server that always answers with an update nothing can
		// identify. Stepping the offset one id at a time would need ~872
		// million round trips to get past a real Telegram id, which is a hot
		// loop for hours; the poll must slow down instead.
		var mu sync.Mutex
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				mu.Lock()
				calls++
				mu.Unlock()
				io.WriteString(w, `{"ok":true,"result":["junk, not an update object"]}`)
				return
			}
			io.WriteString(w, `{"ok":true,"result":[]}`)
		}))
		defer srv.Close()

		tg := newTestTelegram(srv.URL)
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()

		// When polling runs for a moment
		_ = tg.Poll(ctx, discardLogger(), func(context.Context, json.RawMessage) {})

		// Then the request rate stayed sane
		mu.Lock()
		n := calls
		mu.Unlock()
		if n > 10 {
			t.Errorf("made %d requests in 600ms; the loop is not paced", n)
		}
	})

	t.Run("Given a remote that ignores the long-poll timeout, When polling runs, Then it does not spin", func(t *testing.T) {
		// Given an API that answers empty immediately, forever — a proxy that
		// drops the timeout parameter behaves exactly like this
		var mu sync.Mutex
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/getUpdates") {
				mu.Lock()
				calls++
				mu.Unlock()
			}
			io.WriteString(w, `{"ok":true,"result":[]}`)
		}))
		defer srv.Close()

		tg := newTestTelegram(srv.URL)
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()

		// When polling runs for a moment
		_ = tg.Poll(ctx, discardLogger(), func(context.Context, json.RawMessage) {})

		// Then the request rate stayed sane. Unpaced this measured tens of
		// thousands per second, which earns a rate-limit ban.
		mu.Lock()
		n := calls
		mu.Unlock()
		if n > 10 {
			t.Errorf("made %d requests in 600ms; the loop is not paced", n)
		}
	})

	t.Run("Given no bot token, When polling starts, Then it refuses rather than looping on 401", func(t *testing.T) {
		// Given a client with no token
		tg := &Telegram{}

		// When polling starts
		err := tg.Poll(context.Background(), discardLogger(), func(context.Context, json.RawMessage) {})

		// Then it fails immediately
		if err == nil || !strings.Contains(err.Error(), "token") {
			t.Errorf("expected a missing-token error, got %v", err)
		}
	})

	t.Run("Given polling is running, When the context is cancelled, Then it returns", func(t *testing.T) {
		// Given a poll that is holding open
		f := &pollFixture{}
		srv := httptest.NewServer(f.handler())
		defer srv.Close()
		tg := newTestTelegram(srv.URL)
		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan error, 1)
		go func() {
			done <- tg.Poll(ctx, discardLogger(), func(context.Context, json.RawMessage) {})
		}()
		waitFor(t, func() bool { calls, _, _ := f.snapshot(); return calls > 0 })

		// When the context is cancelled
		cancel()

		// Then Poll returns instead of leaking the goroutine past shutdown
		select {
		case err := <-done:
			if err == nil {
				t.Error("expected the context error")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Poll did not return after cancellation")
		}
	})
}

// TestPollNeverLogsTheToken pins the redaction contract on the polling path: the
// token is in every request URL, so a transport error would otherwise carry it
// into the logs on the first network blip.
func TestPollNeverLogsTheToken(t *testing.T) {
	// Given an API that fails every getUpdates
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"ok":false,"description":"Unauthorized"}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	var buf strings.Builder
	tg := newTestTelegram(srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	// When polling runs and fails
	_ = tg.Poll(ctx, slog.New(slog.NewTextHandler(&buf, nil)), func(context.Context, json.RawMessage) {})

	// Then no log line carries the bot token
	if strings.Contains(buf.String(), testToken) {
		t.Errorf("the bot token reached the log: %q", buf.String())
	}
}
