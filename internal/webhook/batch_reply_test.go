package webhook_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// TestLongListReplyIsBatched pins that a reply larger than Telegram's 4096-byte
// message limit is split into several messages rather than posted as one.
// Sent whole, Telegram answers 400 and the owner gets silence — the rules were
// already written, so the state changed and the confirmation vanished.
func TestLongListReplyIsBatched(t *testing.T) {
	srv, st, spy := newTestServer(t)

	// Given enough rules that the /watch list reply cannot fit one message
	ctx := t.Context()
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("rule-%02d-%s", i, strings.Repeat("x", 40))
		if err := st.PutRule(ctx, config.Rule{Name: name, Model: "macbookpro", Expect: 50000}); err != nil {
			t.Fatalf("put rule: %v", err)
		}
	}

	// When the owner asks for the list
	post(t, srv, testSecret, strings.NewReader(updateJSON("/watch list", ownerID, 0, false)))

	// Then the reply arrives as several messages, each within the limit
	msgs := spy.messages()
	if len(msgs) < 2 {
		t.Fatalf("a >4096-byte reply should be split, got %d message(s)", len(msgs))
	}
	for i, m := range msgs {
		if len(m) > 4096 {
			t.Errorf("message %d is %d bytes, above Telegram's 4096 limit", i, len(m))
		}
	}

	// And nothing was lost in the split: first rule, last rule and the total
	// line all made it into some message
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"rule-00-", "rule-59-", "60 rules total."} {
		if !strings.Contains(all, want) {
			t.Errorf("batched reply lost %q", want)
		}
	}
}
