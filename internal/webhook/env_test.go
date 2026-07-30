package webhook_test

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/webhook"
)

// TestFromEnvEnablement proves the enable/disable/fatal contract: commands are
// disabled only when the owner id is absent, and every other bad configuration
// is a startup error naming the variable at fault rather than a running bot with
// a check that cannot fire.
func TestFromEnvEnablement(t *testing.T) {
	tests := []struct {
		name        string
		secret      string
		owner       string
		wantErr     string // substring the startup error must name; empty means no error
		wantEnabled bool   // whether a handler comes back when there is no error
	}{
		{
			name:        "Given both the secret and the owner id, When built from the environment, Then commands are enabled",
			secret:      testSecret,
			owner:       "4242",
			wantEnabled: true,
		},
		{
			name:    "Given an owner id but no secret, When built from the environment, Then startup fails naming the secret variable",
			secret:  "",
			owner:   "4242",
			wantErr: "TELEGRAM_WEBHOOK_SECRET",
		},
		{
			name:    "Given a whitespace-only secret, When built from the environment, Then startup fails naming the secret variable",
			secret:  "   ",
			owner:   "4242",
			wantErr: "TELEGRAM_WEBHOOK_SECRET",
		},
		{
			name:        "Given a secret but no owner id, When built from the environment, Then commands are disabled",
			secret:      testSecret,
			owner:       "",
			wantEnabled: false,
		},
		{
			name:    "Given an unparsable owner id, When built from the environment, Then startup fails naming the owner variable",
			secret:  testSecret,
			owner:   "not-a-number",
			wantErr: "TELEGRAM_OWNER_ID",
		},
		{
			// New rejects a zero owner id as well, so this asserts FromEnv's own
			// message: otherwise the backstop would keep the case green even if
			// this guard were removed.
			name:    "Given a zero owner id, When built from the environment, Then startup fails rather than authorizing nobody's id",
			secret:  testSecret,
			owner:   "0",
			wantErr: "TELEGRAM_OWNER_ID must not be zero",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given the configured environment
			t.Setenv("TELEGRAM_WEBHOOK_SECRET", tt.secret)
			t.Setenv("TELEGRAM_OWNER_ID", tt.owner)

			// When the webhook is built from the environment
			h, err := webhook.FromEnv(&command.Executor{}, &spySender{}, discardLog())

			// Then a bad configuration is a startup error naming the variable
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected a startup error naming %s, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error should name %s, got %q", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected startup error: %v", err)
			}

			// And a handler comes back only when commands are enabled
			if enabled := h != nil; enabled != tt.wantEnabled {
				t.Errorf("enabled = %v, want %v", enabled, tt.wantEnabled)
			}
		})
	}
}

// TestFromEnvIgnoresTheChatID proves TELEGRAM_CHAT_ID is not reused for
// authorization: it is a notification destination and may be a group or channel
// id, which is not a user id.
func TestFromEnvIgnoresTheChatID(t *testing.T) {
	// Given a chat id set to a group and no owner id
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", testSecret)
	t.Setenv("TELEGRAM_CHAT_ID", "-1001234567890")
	t.Setenv("TELEGRAM_OWNER_ID", "")

	// When the webhook is built from the environment
	h, err := webhook.FromEnv(&command.Executor{}, &spySender{}, discardLog())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Then commands are disabled rather than authorizing the group id
	if h != nil {
		t.Error("the chat id was accepted as the authorization subject")
	}
}

// TestFromEnvLogsAFingerprintNotTheSecret pins the one line that mentions the
// secret at startup: an operator needs to know which value is loaded, and a log
// aggregator must never receive the value itself.
func TestFromEnvLogsAFingerprintNotTheSecret(t *testing.T) {
	// Given a configured webhook and a captured log
	t.Setenv("TELEGRAM_WEBHOOK_SECRET", testSecret)
	t.Setenv("TELEGRAM_OWNER_ID", "4242")
	var buf strings.Builder

	// When the webhook is built from the environment
	if _, err := webhook.FromEnv(&command.Executor{}, &spySender{}, slog.New(slog.NewTextHandler(&buf, nil))); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Then the log carries the fingerprint and not the secret
	got := buf.String()
	if strings.Contains(got, testSecret) {
		t.Errorf("the secret reached the log: %q", got)
	}
	if !strings.Contains(got, webhook.Fingerprint(testSecret)) {
		t.Errorf("expected the secret fingerprint in %q", got)
	}
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
