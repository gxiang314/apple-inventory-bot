package command

import (
	"html"

	"github.com/gxiang314/apple-inventory-bot/internal/chat"
)

// Reply renders a plain-text reply from Execute for one chat platform.
//
// Execute deliberately returns unescaped text: it does not know which platform
// the reply is bound for, and a package that escaped eagerly would double-escape
// on a platform that wanted none. Reply is the single place that decision is
// made, and the renderer is what knows how to make it.
//
// Escaping is not cosmetic. A rule name is user-supplied text echoed back into
// the reply, so a name like "<b>x" reaches Telegram as an unbalanced tag, and
// Telegram answers parse_mode=HTML it cannot parse with a 400 — breaking the
// owner's own alert delivery, not merely mangling one reply.
func Reply(r chat.Renderer, text string) string {
	if r == nil {
		// No renderer means no knowledge of the target's markup mode, so assume
		// it has one: over-escaping is visible, under-escaping is exploitable.
		return html.EscapeString(text)
	}
	return r.Escape(text)
}
