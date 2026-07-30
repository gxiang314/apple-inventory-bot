package webhook_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

// The secret token is what proves Telegram sent the request. Without it, the
// from.id check is worthless: from.id is just attacker-controlled JSON in a
// forged POST, and anyone who learns the webhook URL can impersonate the owner
// completely.
//
// The rest of the suite always sends the correct secret, so removing the
// comparison entirely left every test green — the guard was unverified. These
// cases pin it.
func TestWebhookRejectsBadSecret(t *testing.T) {
	tests := []struct {
		name   string
		secret string // "" means the header is not sent at all
	}{
		{"the header is absent entirely", ""},
		{"the secret is wrong", "not-the-secret"},
		{"the secret is empty but present", " "},
		{"the secret is a prefix of the real one", testSecret[:len(testSecret)-1]},
		{"the secret differs only in case", strings.ToUpper(testSecret)},
		{"the secret has an extra leading character", "x" + testSecret},
		// Not tested: a secret differing only by surrounding whitespace. Go's
		// HTTP layer strips that in transit, so " s " and "s" are the same
		// request on the wire and no server can tell them apart. Telegram's
		// documented charset (A-Za-z0-9_-) excludes whitespace anyway.
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a webhook and a command that would mutate state if it ran
			srv, st, spy := newTestServer(t)

			// When the update arrives without a valid secret
			resp := post(t, srv, tt.secret, strings.NewReader(updateJSON(addRule("sneaky"), ownerID, 0, false)))

			// Then the request is refused
			if resp.StatusCode == http.StatusOK && len(spy.messages()) > 0 {
				t.Errorf("the command executed without a valid secret; replies: %v", spy.messages())
			}

			// And nothing was written
			rules, err := st.Rules(context.Background())
			if err != nil {
				t.Fatalf("read rules: %v", err)
			}
			if len(rules) != 0 {
				t.Errorf("state mutated without a valid secret: %+v", rules)
			}
			if len(spy.messages()) != 0 {
				t.Errorf("a reply was sent without a valid secret: %v", spy.messages())
			}
		})
	}
}

// The correct secret must still work, so the test above cannot pass merely
// because everything is rejected.
func TestWebhookAcceptsTheCorrectSecret(t *testing.T) {
	// Given a webhook
	srv, st, spy := newTestServer(t)

	// When an authorized owner sends a valid command with the right secret
	resp := post(t, srv, testSecret, strings.NewReader(updateJSON(addRule("legit"), ownerID, 0, false)))

	// Then it is accepted and acted on
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	rules, err := st.Rules(context.Background())
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	if len(rules) != 1 || !strings.EqualFold(rules[0].Name, "legit") {
		t.Errorf("the rule was not stored: %+v", rules)
	}
	if len(spy.messages()) == 0 {
		t.Error("no reply was sent for an authorized command")
	}
}

// newHandlerWithSecret builds a handler with everything valid except the secret
// under test, so a failure can only come from secret validation.
func newHandlerWithSecret(t *testing.T, secret string) (*webhook.Handler, error) {
	t.Helper()
	return webhook.New(webhook.Config{
		Secret:   secret,
		OwnerID:  ownerID,
		Executor: &command.Executor{},
		Sender:   &spySender{},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// Telegram rejects a secret outside A-Za-z0-9_- at setWebhook time. Accepting
// one here means the bot starts, reports healthy, and silently never receives an
// update — the worst kind of failure, because nothing looks wrong. Fail at
// startup and name the reason instead.
func TestNewRejectsSecretsTelegramWouldRefuse(t *testing.T) {
	tests := []struct {
		name   string
		secret string
	}{
		{"a space inside", "abc def"},
		{"a colon", "abc:def"},
		{"a slash", "abc/def"},
		{"a plus from careless base64", "abc+def"},
		{"an equals from base64 padding", "abcdef=="},
		{"a non-ASCII character", "abcdéf"},
		{"an emoji", "abc🔒def"},
		{"longer than 256 characters", strings.Repeat("a", 257)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a secret Telegram's charset does not allow
			// When the handler is constructed
			_, err := newHandlerWithSecret(t, tt.secret)
			// Then startup fails rather than serving a webhook that can never work
			if err == nil {
				t.Fatalf("New accepted a secret Telegram would refuse: %q", tt.secret)
			}
			t.Logf("rejected: %v", err)
		})
	}
}

// The base64url alphabet Telegram does allow must still be accepted, so the test
// above cannot pass by rejecting everything.
func TestNewAcceptsATelegramLegalSecret(t *testing.T) {
	for _, ok := range []string{
		"s3cret-token",
		"AbCdEf_0123456789-xyz",
		strings.Repeat("a", 256),
	} {
		t.Run(ok[:min(12, len(ok))], func(t *testing.T) {
			if _, err := newHandlerWithSecret(t, ok); err != nil {
				t.Errorf("New rejected a legal secret %q: %v", ok, err)
			}
		})
	}
}
