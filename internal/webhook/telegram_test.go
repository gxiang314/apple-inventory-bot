package webhook_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

const (
	testSecret = "s3cret-token"
	ownerID    = int64(4242)
	strangerID = int64(9999)
)

// spySender records what the handler tried to send instead of calling Telegram.
type spySender struct {
	mu   sync.Mutex
	sent []string
	err  error
}

func (s *spySender) Send(_ context.Context, msg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, msg)
	return s.err
}

func (s *spySender) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

// newTestServer wires a real Gin router around the webhook and returns it with
// the store and the spy, so a test can assert on HTTP status, stored state and
// the outbound reply from one place.
func newTestServer(t *testing.T) (*httptest.Server, *store.Store, *spySender) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	// In memory only: never a file on disk.
	st, err := store.Open(store.OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	spy := &spySender{}
	h, err := webhook.New(webhook.Config{
		Secret:   testSecret,
		OwnerID:  ownerID,
		Executor: &command.Executor{Store: st},
		Sender:   spy,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("new webhook: %v", err)
	}

	r := gin.New()
	r.POST("/webhook/telegram", h.Handle)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, st, spy
}

// post sends body to the webhook with the given secret header. An empty header
// value means the header is not sent at all.
func post(t *testing.T, srv *httptest.Server, secret string, body io.Reader) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/webhook/telegram", body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", secret)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// addRule is a command that mutates state, so "no mutation" is checkable.
func addRule(name string) string {
	return fmt.Sprintf("/watch add name=%s expect=1000", name)
}

func updateJSON(text string, from, senderChat int64, omitFrom bool) string {
	var parts []string
	parts = append(parts, `"chat":{"id":55,"type":"private"}`)
	if !omitFrom {
		parts = append(parts, fmt.Sprintf(`"from":{"id":%d,"is_bot":false,"first_name":"O"}`, from))
	}
	if senderChat != 0 {
		parts = append(parts, fmt.Sprintf(`"sender_chat":{"id":%d,"type":"supergroup"}`, senderChat))
	}
	parts = append(parts, fmt.Sprintf(`"text":%q`, text))
	return fmt.Sprintf(`{"update_id":1,"message":{%s}}`, strings.Join(parts, ","))
}

// TestWebhookAuthorization is the authorization table: every update shape that
// must be refused, and the one that must be allowed.
func TestWebhookAuthorization(t *testing.T) {
	tests := []struct {
		name       string
		secret     string
		body       string
		wantStatus int
		wantRules  int // rules in the store afterwards
		wantSent   bool
	}{
		{
			name:       "Given the correct secret and the owner's user id, When a command arrives, Then it executes and the reply is sent",
			secret:     testSecret,
			body:       updateJSON(addRule("allowed"), ownerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  1,
			wantSent:   true,
		},
		{
			name:       "Given the correct secret but a stranger's user id, When a command arrives, Then it is rejected with 200 and nothing mutates",
			secret:     testSecret,
			body:       updateJSON(addRule("stranger"), strangerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given no secret header at all, When a command arrives, Then it is rejected and nothing mutates",
			secret:     "",
			body:       updateJSON(addRule("nosecret"), ownerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given a wrong secret, When a command arrives, Then it is rejected and nothing mutates",
			secret:     "not-the-secret",
			body:       updateJSON(addRule("wrongsecret"), ownerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given a same-length wrong secret, When a command arrives, Then it is still rejected",
			secret:     strings.Repeat("x", len(testSecret)),
			body:       updateJSON(addRule("samelen"), ownerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given a channel post with no message field, When it arrives, Then it is rejected without panicking",
			secret:     testSecret,
			body:       `{"update_id":2,"channel_post":{"chat":{"id":7,"type":"channel"},"text":"/watch add name=chan expect=1"}}`,
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given a message with no from field, When it arrives, Then it is rejected without panicking",
			secret:     testSecret,
			body:       updateJSON(addRule("nofrom"), 0, 0, true),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given an anonymous group admin whose sender_chat is set and whose fake from id equals the owner, When it arrives, Then it is rejected",
			secret:     testSecret,
			body:       updateJSON(addRule("anonadmin"), ownerID, 777, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given malformed JSON, When it arrives, Then the answer is 200 and nothing mutates",
			secret:     testSecret,
			body:       `{"update_id":3,"message":{"from":{"id":`,
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given an empty body, When it arrives, Then the answer is 200 and nothing mutates",
			secret:     testSecret,
			body:       ``,
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given a message with no text, When it arrives, Then it is ignored and nothing mutates",
			secret:     testSecret,
			body:       `{"update_id":4,"message":{"chat":{"id":55},"from":{"id":4242},"photo":[]}}`,
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   false,
		},
		{
			name:       "Given an unparsable command from the owner, When it arrives, Then the error is answered as a reply and nothing mutates",
			secret:     testSecret,
			body:       updateJSON("/nonsense", ownerID, 0, false),
			wantStatus: http.StatusOK,
			wantRules:  0,
			wantSent:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a webhook wired to an empty in-memory store
			srv, st, spy := newTestServer(t)

			// When the crafted update arrives
			resp := post(t, srv, tt.secret, strings.NewReader(tt.body))

			// Then the HTTP status is as expected
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status: got %d, want %d", resp.StatusCode, tt.wantStatus)
			}

			// And the store mutated only where authorization allowed it
			rules, err := st.Rules(context.Background())
			if err != nil {
				t.Fatalf("read rules: %v", err)
			}
			if len(rules) != tt.wantRules {
				t.Errorf("rules in store: got %d (%v), want %d", len(rules), rules, tt.wantRules)
			}

			// And a reply went out only when the command was allowed to run
			if sent := len(spy.messages()) > 0; sent != tt.wantSent {
				t.Errorf("reply sent: got %v, want %v (messages %q)", sent, tt.wantSent, spy.messages())
			}
		})
	}
}

// TestWebhookAlwaysAnswersOK proves no rejection path returns a retry-inducing
// status: a non-2xx makes Telegram redeliver, amplifying attacker traffic.
func TestWebhookAlwaysAnswersOK(t *testing.T) {
	bodies := []string{
		``,
		`{`,
		`[]`,
		`null`,
		`{"update_id":1}`,
		`{"update_id":1,"message":null}`,
		`{"update_id":1,"message":{}}`,
		`{"update_id":1,"edited_message":{"from":{"id":4242},"text":"/watch clear"}}`,
		`{"update_id":1,"my_chat_member":{"from":{"id":4242}}}`,
		updateJSON("/watch clear", ownerID, 0, false),
		updateJSON("/watch clear", strangerID, 0, false),
	}

	for _, secret := range []string{testSecret, "wrong", ""} {
		for i, body := range bodies {
			t.Run(fmt.Sprintf("Given secret %q and body %d, When it arrives, Then the answer is 200", secret, i), func(t *testing.T) {
				srv, _, _ := newTestServer(t)
				resp := post(t, srv, secret, strings.NewReader(body))
				if resp.StatusCode != http.StatusOK {
					t.Errorf("status: got %d, want 200", resp.StatusCode)
				}
			})
		}
	}
}

// TestWebhookRejectsOversizedBody proves the body cap is enforced and that an
// oversized body cannot mutate state.
func TestWebhookRejectsOversizedBody(t *testing.T) {
	// Given a valid command padded past the 1 MiB cap with a long field value
	srv, st, spy := newTestServer(t)
	padding := strings.Repeat("A", 2<<20)
	body := updateJSON("/watch add name=huge model="+padding, ownerID, 0, false)
	if len(body) <= 1<<20 {
		t.Fatalf("test body is only %d bytes, expected over 1 MiB", len(body))
	}

	// When it is posted with the correct secret
	resp := post(t, srv, testSecret, strings.NewReader(body))

	// Then the answer is still 200 and no rule was stored
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status: got %d, want 200", resp.StatusCode)
	}
	rules, err := st.Rules(context.Background())
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	if len(rules) != 0 {
		t.Errorf("rules in store: got %d, want 0", len(rules))
	}
	if msgs := spy.messages(); len(msgs) != 0 {
		t.Errorf("reply sent for oversized body: %q", msgs)
	}
}

// TestWebhookRejectsBeforeReadingBody proves the secret is checked before the
// body is touched: headers arrive first, so an unauthenticated oversized POST
// must be refused without buffering it.
//
// The body is swapped for a tripwire reader by middleware sitting between the
// router and the handler, so what is observed is the handler's own read, not the
// client's write.
func TestWebhookRejectsBeforeReadingBody(t *testing.T) {
	tests := []struct {
		name     string
		secret   string
		wantRead bool
	}{
		{
			name:     "Given a wrong secret, When the update arrives, Then the body is never read",
			secret:   "wrong-secret",
			wantRead: false,
		},
		{
			name:     "Given no secret header, When the update arrives, Then the body is never read",
			secret:   "",
			wantRead: false,
		},
		{
			name:     "Given the correct secret, When the update arrives, Then the body IS read (the tripwire works)",
			secret:   testSecret,
			wantRead: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a handler whose request body is a tripwire
			gin.SetMode(gin.TestMode)
			st, err := store.Open(store.OpenMemory(t.Name()))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			t.Cleanup(func() { st.Close() })

			h, err := webhook.New(webhook.Config{
				Secret:   testSecret,
				OwnerID:  ownerID,
				Executor: &command.Executor{Store: st},
				Sender:   &spySender{},
				Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			if err != nil {
				t.Fatalf("new webhook: %v", err)
			}

			tripwire := &exploderReader{}
			r := gin.New()
			r.POST("/webhook/telegram", func(c *gin.Context) {
				c.Request.Body = io.NopCloser(tripwire)
				h.Handle(c)
			})
			srv := httptest.NewServer(r)
			t.Cleanup(srv.Close)

			// When the request arrives with this secret
			resp := post(t, srv, tt.secret, strings.NewReader(`{"update_id":1}`))

			// Then the answer is 200 either way
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status: got %d, want 200", resp.StatusCode)
			}

			// And the body was read only once authentication had passed
			if got := tripwire.read.Load(); got != tt.wantRead {
				t.Errorf("body read: got %v, want %v", got, tt.wantRead)
			}
		})
	}
}

// TestWebhookRepliesAreEscaped proves a hostile rule name cannot reach Telegram
// as live markup or an unbalanced tag, which Telegram answers with a 400.
func TestWebhookRepliesAreEscaped(t *testing.T) {
	// Given the owner adding a rule whose name contains markup
	srv, _, spy := newTestServer(t)
	body := updateJSON("/watch add name=<b>boom expect=1000", ownerID, 0, false)

	// When it is posted with the correct secret
	post(t, srv, testSecret, strings.NewReader(body))

	// Then the reply that went out carries no raw tag
	msgs := spy.messages()
	if len(msgs) != 1 {
		t.Fatalf("expected exactly one reply, got %d: %q", len(msgs), msgs)
	}
	if strings.Contains(msgs[0], "<b>") {
		t.Errorf("reply contains a raw tag: %q", msgs[0])
	}
	if !strings.Contains(msgs[0], "&lt;b&gt;") {
		t.Errorf("reply is not HTML-escaped: %q", msgs[0])
	}
}

// TestNewRefusesMissingSecret proves the fail-closed startup contract: with no
// secret there must be no handler at all, since an empty expected secret would
// make a request carrying no header compare equal.
func TestNewRefusesMissingSecret(t *testing.T) {
	tests := []struct {
		name   string
		secret string
	}{
		{name: "Given an unset secret, When the webhook is built, Then it is a startup error", secret: ""},
		{name: "Given a whitespace-only secret, When the webhook is built, Then it is a startup error", secret: "   "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := webhook.New(webhook.Config{
				Secret:   tt.secret,
				OwnerID:  ownerID,
				Executor: &command.Executor{},
				Sender:   &spySender{},
			})
			if err == nil {
				t.Fatal("expected a startup error, got nil")
			}
			if h != nil {
				t.Error("expected no handler when the secret is missing")
			}
			if !strings.Contains(err.Error(), "TELEGRAM_WEBHOOK_SECRET") {
				t.Errorf("the error should name the variable, got %q", err)
			}
		})
	}
}

// TestNewRefusesMissingOwner proves an absent owner id is a startup error too,
// never an "allow everyone" default.
func TestNewRefusesMissingOwner(t *testing.T) {
	// Given a zero owner id
	h, err := webhook.New(webhook.Config{
		Secret:   testSecret,
		OwnerID:  0,
		Executor: &command.Executor{},
		Sender:   &spySender{},
	})

	// Then building the webhook fails and names the variable
	if err == nil {
		t.Fatal("expected a startup error, got nil")
	}
	if h != nil {
		t.Error("expected no handler when the owner id is missing")
	}
	if !strings.Contains(err.Error(), "TELEGRAM_OWNER_ID") {
		t.Errorf("the error should name the variable, got %q", err)
	}
}

// TestFingerprintIsNotTheSecret proves the startup log line cannot be reversed
// into the secret.
func TestFingerprintIsNotTheSecret(t *testing.T) {
	// Given a secret
	sum := sha256.Sum256([]byte(testSecret))
	want := hex.EncodeToString(sum[:])[:8]

	// When it is fingerprinted
	got := webhook.Fingerprint(testSecret)

	// Then the fingerprint is the first 8 hex chars of its sha256, and no part
	// of the secret itself
	if got != want {
		t.Errorf("fingerprint: got %q, want %q", got, want)
	}
	if strings.Contains(got, testSecret) {
		t.Errorf("fingerprint leaks the secret: %q", got)
	}
}

// TestSeedRulesAreUsedByCommands proves the executor the webhook holds carries
// the YAML seed, so /watch seed works over chat.
func TestSeedRulesAreUsedByCommands(t *testing.T) {
	// Given a webhook whose executor has a seed rule
	gin.SetMode(gin.TestMode)
	st, err := store.Open(store.OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	spy := &spySender{}
	h, err := webhook.New(webhook.Config{
		Secret:  testSecret,
		OwnerID: ownerID,
		Executor: &command.Executor{
			Store: st,
			Seed:  []config.Rule{{Name: "seeded", Expect: 100}},
		},
		Sender: spy,
	})
	if err != nil {
		t.Fatalf("new webhook: %v", err)
	}
	r := gin.New()
	r.POST("/webhook/telegram", h.Handle)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	// When the owner seeds over chat
	post(t, srv, testSecret, strings.NewReader(updateJSON("/watch seed", ownerID, 0, false)))

	// Then the seed rule is in the store
	rules, err := st.Rules(context.Background())
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	if len(rules) != 1 || rules[0].Name != "seeded" {
		t.Errorf("rules: got %v, want one rule named seeded", rules)
	}
}
