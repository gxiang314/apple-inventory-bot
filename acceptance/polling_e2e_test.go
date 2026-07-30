//go:build e2e

package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/notify"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

// The scenarios here cover the other way commands reach the bot: it asks
// Telegram for them, instead of Telegram calling it. That is the only transport
// available to a self-hosted bot with no public HTTPS address, which is most of
// them — so "commands work without a domain" is an acceptance criterion, not an
// implementation detail.
//
// The bot's own packages are real throughout: notify.Poll does the HTTP, and
// webhook.Dispatch does the authorization. Only Telegram is played by an
// httptest server.

// fakeBotAPI is Telegram: it hands out a scripted batch of updates, then holds
// the next poll open the way the real long-polling endpoint does, and records
// every reply the bot sends back.
type fakeBotAPI struct {
	mu      sync.Mutex
	batch   string // raw update array served on the second getUpdates
	calls   int
	replies []string
	srv     *httptest.Server
}

func newFakeBotAPI(t *testing.T, batch string) *fakeBotAPI {
	t.Helper()
	f := &fakeBotAPI{batch: batch}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))

		switch {
		case strings.HasSuffix(r.URL.Path, "/deleteWebhook"):
			io.WriteString(w, `{"ok":true,"result":true}`)

		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			f.mu.Lock()
			n := f.calls
			f.calls++
			f.mu.Unlock()
			switch n {
			case 0:
				// The startup backlog drain finds nothing waiting.
				io.WriteString(w, `{"ok":true,"result":[]}`)
			case 1:
				io.WriteString(w, `{"ok":true,"result":[`+f.batch+`]}`)
			default:
				<-r.Context().Done()
			}

		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			f.mu.Lock()
			f.replies = append(f.replies, form.Get("text"))
			f.mu.Unlock()
			io.WriteString(w, `{"ok":true}`)

		default:
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeBotAPI) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.replies...)
}

// pollWorld is a bot receiving commands by polling, with no HTTP route of its
// own — there is nothing for the outside world to reach.
type pollWorld struct {
	*world
	api *fakeBotAPI
}

func newPollWorld(t *testing.T, listURL, batch string) *pollWorld {
	t.Helper()

	w := newWorld(t, listURL)
	w.runner.Rules = nil
	w.runner.RuleSource = w.store

	api := newFakeBotAPI(t, batch)
	// Replies go to the fake API so the scenario can read them, which is also
	// what proves the reply path works end to end.
	tg := &notify.Telegram{Token: "test-token", ChatID: "42", BaseURL: api.srv.URL}

	// No secret: polling serves no route, so there is none to check.
	h, err := webhook.New(webhook.Config{
		OwnerID:  ownerID,
		Polling:  true,
		Executor: &command.Executor{Store: w.store},
		Sender:   tg,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go tg.Poll(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), func(c context.Context, raw json.RawMessage) {
		var u webhook.Update
		if err := json.Unmarshal(raw, &u); err != nil {
			return
		}
		h.Dispatch(c, u)
	})

	return &pollWorld{world: w, api: api}
}

// waitForReply gives the poll loop a moment to deliver, then returns what was
// sent. An empty result after the deadline means nothing arrived.
func (p *pollWorld) waitForReply(t *testing.T) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := p.api.sent(); len(got) > 0 {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func TestTheOwnerCommandsTheBotWithoutAPublicAddress(t *testing.T) {
	// Given a bot with no webhook URL, reachable only by its own polling, and
	// the owner asking it to start watching a machine
	grid := httptest.NewServer(gridHandler(t))
	defer grid.Close()
	p := newPollWorld(t, grid.URL,
		`{"update_id":100,"message":{"from":{"id":4242},"text":"`+addMBP16+`"}}`)

	// When the poll cycle picks the message up
	replies := p.waitForReply(t)

	// Then the bot answered
	if len(replies) == 0 {
		t.Fatal("the owner's command produced no reply: polling never delivered it")
	}
	if !strings.Contains(replies[0], "mbp16") {
		t.Errorf("reply does not confirm the rule: %q", replies[0])
	}

	// And the rule is really in the store, so the next scrape cycle watches it
	rules, err := p.store.Rules(context.Background())
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "mbp16" {
		t.Errorf("store holds %v, want one rule named mbp16", rules)
	}
}

func TestAStrangerCannotCommandTheBotOverPollingEither(t *testing.T) {
	// Given a bot polling for commands, and a stranger trying to wipe the rules
	grid := httptest.NewServer(gridHandler(t))
	defer grid.Close()
	p := newPollWorld(t, grid.URL,
		`{"update_id":100,"message":{"from":{"id":9999},"text":"/watch clear"}},`+
			`{"update_id":101,"message":{"from":{"id":4242},"text":"/watch list"}}`)

	// When both messages are delivered — the owner's second, so its reply is
	// proof the loop got past the stranger's rather than having stalled
	replies := p.waitForReply(t)
	if len(replies) == 0 {
		t.Fatal("the owner's command produced no reply")
	}

	// Then only the owner was answered: the stranger got silence, not an error
	// telling them the bot exists and what it refused
	if len(replies) != 1 {
		t.Errorf("expected exactly one reply, got %d: %v", len(replies), replies)
	}

	// And nothing the stranger asked for happened. Authorization does not move
	// with the transport: pulling an update from Telegram says who sent it, not
	// that they may command anything.
	if got := replies[0]; strings.Contains(got, "Cleared") {
		t.Errorf("a stranger's command was executed: %q", got)
	}
}
