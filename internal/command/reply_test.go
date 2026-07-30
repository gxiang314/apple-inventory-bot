package command

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/chat"
)

// hostileNames are rule names chosen to break a reply that pastes them in raw.
// The unbalanced tags matter as much as the live ones: Telegram answers a
// malformed parse_mode=HTML message with a 400, which would take down the
// owner's own alerts, not just this reply.
var hostileNames = []string{
	"<b>x</b>",
	"<b>x",
	"</b>",
	"<a href='http://evil'>click</a>",
	"<script>alert(1)</script>",
	"a & b",
	"<i>",
	"\"><b>",
}

func TestExecuteReturnsPlainTextWithoutMarkup(t *testing.T) {
	for _, name := range hostileNames {
		t.Run(name, func(t *testing.T) {
			// Given a rule whose name is hostile markup
			e := newExecutor(t)
			cmd, err := Parse("/watch add name=" + name + " expect=1")
			if err != nil {
				t.Skipf("name %q is refused at parse time, which is also safe", name)
			}
			if _, err := e.Execute(t.Context(), cmd); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			// When the rules are listed
			listed := run(t, e, "/watch list")
			// Then Execute has emitted no escaping of its own: it returns the
			// name verbatim as plain text, leaving rendering to the caller.
			if strings.Contains(listed, "&lt;") || strings.Contains(listed, "&amp;") {
				t.Errorf("Execute pre-escaped its output (%q); it must return plain text", listed)
			}
		})
	}
}

func TestReplyNeutralisesHostileRuleNamesForTelegram(t *testing.T) {
	for _, name := range hostileNames {
		t.Run(name, func(t *testing.T) {
			// Given a rule whose name is hostile markup
			e := newExecutor(t)
			cmd, err := Parse("/watch add name=" + name + " expect=1")
			if err != nil {
				t.Skipf("name %q is refused at parse time, which is also safe", name)
			}
			if _, err := e.Execute(t.Context(), cmd); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			plain := run(t, e, "/watch list")

			// When the reply is rendered for Telegram
			out := Reply(chat.TelegramRenderer{}, plain)

			// Then no live markup survives: every angle bracket and ampersand
			// from the name is an entity, so Telegram shows the text and cannot
			// reject the message for an unbalanced tag.
			if strings.Contains(out, "<") || strings.Contains(out, ">") {
				t.Errorf("rendered reply still contains live markup: %q", out)
			}
			// And the name is still legible to the user, not stripped away.
			if !strings.Contains(out, "x") && !strings.Contains(out, "click") &&
				!strings.Contains(out, "alert") && !strings.Contains(out, "b") {
				t.Errorf("rendered reply lost the rule name entirely: %q", out)
			}
		})
	}
}

func TestReplyLeavesPlainRendererTextAlone(t *testing.T) {
	// Given a platform with no markup mode at all
	// When a reply containing angle brackets is rendered
	out := Reply(chat.PlainRenderer{}, "rule <b>x</b>")
	// Then it is passed through unescaped: an entity would show up literally
	if out != "rule <b>x</b>" {
		t.Errorf("Reply(PlainRenderer) = %q, want the text unchanged", out)
	}
}

// A renderer now declares its own escaping, so "which way does an unfamiliar
// platform lean" is no longer this package's call — it is the renderer's. What
// remains this package's responsibility is the case where there is no renderer
// at all: a nil interface must not panic and must not pass markup through.
func TestReplyWithoutARendererStillEscapes(t *testing.T) {
	// Given no renderer
	// When a reply containing markup is rendered
	out := Reply(nil, "rule <b>x</b>")
	// Then it is escaped rather than panicking or trusting the text: assuming a
	// caller meant "no markup mode" would be the unsafe reading.
	if strings.Contains(out, "<b>") {
		t.Errorf("Reply(nil) = %q, want the markup escaped", out)
	}
}

// Every renderer must answer Escape. A platform added later that forgets it will
// not compile, which is the point of putting it on the interface.
func TestEveryRendererEscapesAccordingToItsOwnMarkupMode(t *testing.T) {
	tests := []struct {
		name     string
		renderer chat.Renderer
		in       string
		want     string
	}{
		{
			name:     "Telegram neutralises markup because it parses HTML",
			renderer: chat.TelegramRenderer{},
			in:       "rule <b>x</b> & y",
			want:     "rule &lt;b&gt;x&lt;/b&gt; &amp; y",
		},
		{
			name:     "plain text passes through because an entity would show literally",
			renderer: chat.PlainRenderer{},
			in:       "rule <b>x</b> & y",
			want:     "rule <b>x</b> & y",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Reply(tt.renderer, tt.in); got != tt.want {
				t.Errorf("Reply() = %q, want %q", got, tt.want)
			}
		})
	}
}
