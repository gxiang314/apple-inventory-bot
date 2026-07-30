package notify

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testToken = "123456:SUPER-SECRET-BOT-TOKEN"

// newTestTelegram points a Telegram client at a test server.
func newTestTelegram(baseURL string) *Telegram {
	return &Telegram{
		Token:   testToken,
		ChatID:  "42",
		BaseURL: baseURL,
		HTTP:    &http.Client{Timeout: 5 * time.Second},
	}
}

func TestSend(t *testing.T) {
	t.Run("posts a form-encoded HTML message to the bot endpoint", func(t *testing.T) {
		// Given a Telegram API that records what it received
		var gotPath, gotContentType string
		var gotForm url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotContentType = r.Header.Get("Content-Type")
			body, _ := io.ReadAll(r.Body)
			gotForm, _ = url.ParseQuery(string(body))
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"ok":true}`)
		}))
		defer srv.Close()

		// When sending a message
		err := newTestTelegram(srv.URL).Send(context.Background(), "hello")

		// Then it succeeds and hits sendMessage with the documented parameters
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := "/bot" + testToken + "/sendMessage"; gotPath != want {
			t.Errorf("path = %q, want %q", gotPath, want)
		}
		if !strings.HasPrefix(gotContentType, "application/x-www-form-urlencoded") {
			t.Errorf("content type = %q", gotContentType)
		}
		for k, want := range map[string]string{
			"chat_id":                  "42",
			"text":                     "hello",
			"parse_mode":               "HTML",
			"disable_web_page_preview": "true",
		} {
			if got := gotForm.Get(k); got != want {
				t.Errorf("form[%q] = %q, want %q", k, got, want)
			}
		}
	})

	t.Run("non-2xx response returns an error", func(t *testing.T) {
		// Given an API that rejects the request
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"description":"chat not found"}`)
		}))
		defer srv.Close()

		// When sending
		err := newTestTelegram(srv.URL).Send(context.Background(), "hello")

		// Then the failure surfaces as an error
		if err == nil {
			t.Fatal("expected an error for a non-2xx response")
		}
		if !strings.Contains(err.Error(), "400") {
			t.Errorf("expected the status code in the error, got %q", err.Error())
		}
	})

	t.Run("the bot token never appears in a returned error", func(t *testing.T) {
		// Given an API that fails in a way that echoes the request URL
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, "upstream failure at /bot"+testToken+"/sendMessage")
		}))
		defer srv.Close()

		// When sending
		err := newTestTelegram(srv.URL).Send(context.Background(), "hello")

		// Then the error is present but the literal token is redacted out of it
		if err == nil {
			t.Fatal("expected an error")
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("token leaked into error: %q", err.Error())
		}
		if !strings.Contains(err.Error(), "REDACTED") {
			t.Errorf("expected the token to be replaced by a redaction marker, got %q", err.Error())
		}
	})

	t.Run("transport errors are redacted too", func(t *testing.T) {
		// Given a server that is closed, so the URL (carrying the token) appears
		// in the transport error
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := srv.URL
		srv.Close()

		// When sending to the dead endpoint
		err := newTestTelegram(closedURL).Send(context.Background(), "hello")

		// Then the token does not leak through the transport error
		if err == nil {
			t.Fatal("expected a transport error")
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("token leaked into transport error: %q", err.Error())
		}
	})

	t.Run("missing credentials produce a clear error", func(t *testing.T) {
		tests := []struct {
			name  string
			tg    Telegram
			wants string
		}{
			{"missing token", Telegram{ChatID: "42"}, "token"},
			{"missing chat id", Telegram{Token: testToken}, "chat"},
			{"missing both", Telegram{}, "token"},
			{"blank token is treated as missing", Telegram{Token: "   ", ChatID: "42"}, "token"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				// Given a client with incomplete credentials
				// When sending
				err := tt.tg.Send(context.Background(), "hello")
				// Then it fails fast with a message naming what is missing
				if err == nil {
					t.Fatal("expected an error")
				}
				if !strings.Contains(strings.ToLower(err.Error()), tt.wants) {
					t.Errorf("error %q does not mention %q", err.Error(), tt.wants)
				}
			})
		}
	})

	t.Run("a cancelled context aborts the send", func(t *testing.T) {
		// Given a slow API and a context cancelled before it responds.
		// release unblocks the handler at cleanup: client-side cancellation does
		// not reliably cancel the server handler's context, so without it
		// srv.Close() would wait on the handler forever.
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer srv.Close()
		defer close(release)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()

		// When sending
		err := newTestTelegram(srv.URL).Send(ctx, "hello")

		// Then the send reports the cancellation rather than hanging
		if err == nil {
			t.Fatal("expected a context cancellation error")
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("token leaked into cancellation error: %q", err.Error())
		}
	})

	t.Run("BaseURL defaults to the real Telegram host", func(t *testing.T) {
		// Given a client with no BaseURL configured
		tg := &Telegram{Token: testToken, ChatID: "42"}
		// When resolving its endpoint
		got := tg.endpoint("sendMessage")
		// Then it targets api.telegram.org
		if !strings.HasPrefix(got, "https://api.telegram.org/bot") {
			t.Errorf("endpoint = %q, want the api.telegram.org default", got)
		}
	})
}

func TestRegisterWebhook(t *testing.T) {
	// discardLog keeps test output clean while still exercising the log calls.
	discardLog := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("posts the registration form to setWebhook", func(t *testing.T) {
		// Given a Telegram API that records what it received
		var gotPath string
		var gotForm url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			body, _ := io.ReadAll(r.Body)
			gotForm, _ = url.ParseQuery(string(body))
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, `{"ok":true}`)
		}))
		defer srv.Close()

		// When registering a webhook URL
		err := newTestTelegram(srv.URL).RegisterWebhook(context.Background(), discardLog,
			"https://example.com/webhook/telegram", "s3cret")

		// Then it succeeds and hits setWebhook with the documented parameters
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := "/bot" + testToken + "/setWebhook"; gotPath != want {
			t.Errorf("path = %q, want %q", gotPath, want)
		}
		for k, want := range map[string]string{
			"url":                  "https://example.com/webhook/telegram",
			"secret_token":         "s3cret",
			"allowed_updates":      `["message"]`,
			"drop_pending_updates": "true",
		} {
			if got := gotForm.Get(k); got != want {
				t.Errorf("form[%q] = %q, want %q", k, got, want)
			}
		}
	})

	t.Run("an empty hook URL is a no-op", func(t *testing.T) {
		// Given an API that must never be called
		called := false
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
		}))
		defer srv.Close()

		for _, hookURL := range []string{"", "   "} {
			// When registering with no URL configured
			err := newTestTelegram(srv.URL).RegisterWebhook(context.Background(), discardLog, hookURL, "s3cret")

			// Then registration is skipped silently
			if err != nil {
				t.Errorf("hookURL %q: unexpected error: %v", hookURL, err)
			}
			if called {
				t.Errorf("hookURL %q: registration was attempted", hookURL)
			}
		}
	})

	t.Run("a hook URL without a token is an error", func(t *testing.T) {
		// Given a client with no bot token
		tg := &Telegram{ChatID: "42"}
		// When registering
		err := tg.RegisterWebhook(context.Background(), discardLog, "https://example.com/hook", "")
		// Then it fails fast rather than posting an unauthenticated request
		if err == nil {
			t.Fatal("expected an error")
		}
		if !strings.Contains(strings.ToLower(err.Error()), "token") {
			t.Errorf("error %q does not mention the missing token", err.Error())
		}
	})

	t.Run("non-2xx response returns an error", func(t *testing.T) {
		// Given an API that rejects the registration
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"ok":false,"description":"unauthorized"}`)
		}))
		defer srv.Close()

		// When registering
		err := newTestTelegram(srv.URL).RegisterWebhook(context.Background(), discardLog,
			"https://example.com/hook", "s3cret")

		// Then the failure surfaces as an error naming the status
		if err == nil {
			t.Fatal("expected an error for a non-2xx response")
		}
		if !strings.Contains(err.Error(), "401") {
			t.Errorf("expected the status code in the error, got %q", err.Error())
		}
	})

	t.Run("the bot token never appears in a returned error", func(t *testing.T) {
		// Given an API that fails in a way that echoes the request URL
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, "upstream failure at /bot"+testToken+"/setWebhook")
		}))
		defer srv.Close()

		// When registering
		err := newTestTelegram(srv.URL).RegisterWebhook(context.Background(), discardLog,
			"https://example.com/hook", "s3cret")

		// Then the error is present but the literal token is redacted out of it
		if err == nil {
			t.Fatal("expected an error")
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("token leaked into error: %q", err.Error())
		}
	})

	t.Run("transport errors are redacted too", func(t *testing.T) {
		// Given a server that is closed, so the URL (carrying the token) appears
		// in the transport error
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := srv.URL
		srv.Close()

		// When registering against the dead endpoint
		err := newTestTelegram(closedURL).RegisterWebhook(context.Background(), discardLog,
			"https://example.com/hook", "s3cret")

		// Then the token does not leak through the transport error
		if err == nil {
			t.Fatal("expected a transport error")
		}
		if strings.Contains(err.Error(), testToken) {
			t.Errorf("token leaked into transport error: %q", err.Error())
		}
	})

	t.Run("only the hook URL's host is logged, never its path or the secret", func(t *testing.T) {
		// Given a successful API and a hook URL whose path is itself a secret
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		var logged strings.Builder
		log := slog.New(slog.NewTextHandler(&logged, nil))

		// When registering
		err := newTestTelegram(srv.URL).RegisterWebhook(context.Background(), log,
			"https://example.com/secret-path-segment", "s3cret-value")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		// Then the host is logged and the sensitive parts are not
		out := logged.String()
		if !strings.Contains(out, "example.com") {
			t.Errorf("expected the host in the log, got %q", out)
		}
		for _, secret := range []string{"secret-path-segment", "s3cret-value", testToken} {
			if strings.Contains(out, secret) {
				t.Errorf("%q leaked into the log: %q", secret, out)
			}
		}
	})
}

func TestBatch(t *testing.T) {
	t.Run("joins items into a single message when they fit", func(t *testing.T) {
		// Given a few short items
		items := []string{"a", "b", "c"}
		// When batching
		got := Batch(items)
		// Then they travel as one message
		if len(got) != 1 {
			t.Fatalf("got %d messages, want 1: %q", len(got), got)
		}
		for _, it := range items {
			if !strings.Contains(got[0], it) {
				t.Errorf("message missing item %q", it)
			}
		}
	})

	t.Run("no items produce no messages", func(t *testing.T) {
		// Given nothing to send
		// When batching
		got := Batch(nil)
		// Then there is nothing to send
		if len(got) != 0 {
			t.Errorf("got %d messages, want 0", len(got))
		}
	})

	t.Run("splits into multiple messages at the 4096 limit", func(t *testing.T) {
		// Given items that together exceed the limit but individually fit
		item := strings.Repeat("x", 1500)
		items := []string{item, item, item, item}

		// When batching
		got := Batch(items)

		// Then every message stays under the limit and nothing is lost
		if len(got) < 2 {
			t.Fatalf("got %d messages, want at least 2", len(got))
		}
		total := 0
		for i, m := range got {
			if len(m) > TelegramMaxMessage {
				t.Errorf("message %d is %d chars, over the %d limit", i, len(m), TelegramMaxMessage)
			}
			total += strings.Count(m, item)
		}
		if total != len(items) {
			t.Errorf("got %d items across messages, want %d", total, len(items))
		}
	})

	t.Run("never splits an individual item across messages", func(t *testing.T) {
		// Given items sized so a naive character split would cut one in half
		item := strings.Repeat("y", 3000)
		// When batching two of them
		got := Batch([]string{item, item})
		// Then each message carries whole items only
		if len(got) != 2 {
			t.Fatalf("got %d messages, want 2", len(got))
		}
		for i, m := range got {
			if !strings.Contains(m, item) {
				t.Errorf("message %d does not contain a whole item", i)
			}
		}
	})

	t.Run("an oversized single item is truncated rather than dropped", func(t *testing.T) {
		// Given one item that alone exceeds the Telegram limit
		huge := strings.Repeat("z", TelegramMaxMessage+500)

		// When batching it
		got := Batch([]string{huge})

		// Then it is still emitted, truncated to fit
		if len(got) != 1 {
			t.Fatalf("got %d messages, want 1 (the item must not be dropped)", len(got))
		}
		if len(got[0]) > TelegramMaxMessage {
			t.Errorf("message is %d chars, over the %d limit", len(got[0]), TelegramMaxMessage)
		}
		if !strings.Contains(got[0], "zzz") {
			t.Errorf("expected the item's content to survive truncation")
		}
	})

	t.Run("an oversized item does not swallow its neighbours", func(t *testing.T) {
		// Given an oversized item followed by a normal one
		huge := strings.Repeat("z", TelegramMaxMessage+500)
		// When batching
		got := Batch([]string{huge, "keepme"})
		// Then the normal item is still delivered somewhere
		joined := strings.Join(got, "\n")
		if !strings.Contains(joined, "keepme") {
			t.Errorf("neighbouring item was dropped\n--- got ---\n%q", got)
		}
		for i, m := range got {
			if len(m) > TelegramMaxMessage {
				t.Errorf("message %d is %d chars, over the limit", i, len(m))
			}
		}
	})
}
