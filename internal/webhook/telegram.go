// Package webhook serves Telegram's command webhook: it authenticates the
// request, authorizes the sender, and hands the message text to internal/command.
//
// It owns the trust boundary. Everything past it — parsing, validation, the
// store — assumes the caller is the single authorized owner, so every check that
// establishes that lives here and nowhere else.
package webhook

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/notify"
)

// secretHeader is the header Telegram sets to the value given to setWebhook.
const secretHeader = "X-Telegram-Bot-Api-Secret-Token" //nolint:gosec // a header name, not a credential

// maxBody caps the update JSON. Neither net/http nor Gin limits body size, so
// without this an unbounded POST is an out-of-memory kill on the container.
// Telegram's own updates are kilobytes; 1 MiB is generous.
const maxBody = 1 << 20

// maxSecretLen is Telegram's documented ceiling for the setWebhook secret.
const maxSecretLen = 256

// invalidSecretRune reports whether r is outside the charset Telegram documents
// for the secret token: A-Z, a-z, 0-9, underscore and hyphen.
func invalidSecretRune(r rune) bool {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		return false
	case r == '_' || r == '-':
		return false
	default:
		return true
	}
}

// User is the sender of a message. Only the id matters here: it is the
// authorization subject.
type User struct {
	ID int64 `json:"id"`
}

// Chat is a chat id. Present on Message.SenderChat, which is what makes an
// anonymous admin recognisable.
type Chat struct {
	ID int64 `json:"id"`
}

// Message is the only update field this package reads.
//
// From is a pointer because it is genuinely absent on channel posts and on
// automatic forwards, and a value type would silently turn "absent" into user 0.
// SenderChat is a pointer for the same reason: nil means "a real user sent this".
type Message struct {
	From       *User  `json:"from"`
	SenderChat *Chat  `json:"sender_chat"`
	Text       string `json:"text"`
}

// Update is one Telegram update, narrowed to the single field this package acts
// on. Every other field — edited_message, channel_post, callback_query, whatever
// Telegram adds next — is ignored by construction rather than by a filter that
// has to be kept current, so a new update type cannot open a new path.
//
// DisallowUnknownFields is deliberately NOT used: Telegram adds fields to the
// API regularly, and rejecting an update because it carried a field this struct
// has never heard of would break the webhook on Telegram's schedule.
type Update struct {
	Message *Message `json:"message"`
}

// Executor runs a parsed command. *command.Executor satisfies it.
type Executor interface {
	Execute(ctx context.Context, c command.Cmd) (string, error)
}

// Sender delivers the reply. *notify.Telegram satisfies it.
type Sender interface {
	Send(ctx context.Context, msg string) error
}

// Config is everything the handler needs. OwnerID is always required; Secret is
// required unless Polling is set. See New.
type Config struct {
	Secret  string
	OwnerID int64
	// Polling means updates arrive over a connection this bot opened to
	// Telegram rather than through the public HTTP route, so there is no
	// secret token to check and none is required. It does NOT relax the sender
	// check: see Dispatch.
	Polling  bool
	Executor Executor
	Sender   Sender
	Log      *slog.Logger
}

// Handler serves the webhook for exactly one authorized user.
type Handler struct {
	secret   []byte
	ownerID  int64
	executor Executor
	sender   Sender
	log      *slog.Logger
}

// New builds the handler, or fails.
//
// It fails closed on a missing secret rather than deferring to the request path.
// A runtime `if got != want` with an empty want compares "" == "" for a request
// that sends no header at all, which is a total authentication bypass. Refusing
// at startup means no request path exists that could skip the check.
//
// A missing owner id fails the same way: there is no safe default, and "allow
// everyone" is the only other option.
func New(cfg Config) (*Handler, error) {
	// Trimming surrounding whitespace is safe and almost always what the
	// operator meant: a trailing space in a .env file is a typo, and Go's HTTP
	// layer strips it from the header in transit anyway, so an untrimmed secret
	// could never match what arrives.
	secret := strings.TrimSpace(cfg.Secret)
	// Empty is allowed only when polling, where no HTTP route is served and
	// there is therefore no secret comparison to get wrong. On the webhook path
	// this still fails closed: a runtime `if got != want` with an empty want
	// compares "" == "" for a request that sends no header at all.
	if secret == "" && !cfg.Polling {
		return nil, errors.New("webhook: TELEGRAM_WEBHOOK_SECRET is required to serve the command webhook")
	}
	// Telegram documents the secret as 1-256 characters of A-Z, a-z, 0-9, _ and
	// - only. A secret outside that set is rejected by setWebhook, so the bot
	// would start, look healthy, and never receive a single update. Failing here
	// names the real problem instead. Still checked when polling: the value is
	// unused there, but a bad one is a latent failure the day a webhook URL is
	// added, and it costs nothing to reject now.
	if len(secret) > maxSecretLen {
		return nil, fmt.Errorf("webhook: TELEGRAM_WEBHOOK_SECRET is %d characters; Telegram allows at most %d", len(secret), maxSecretLen)
	}
	if i := strings.IndexFunc(secret, invalidSecretRune); i >= 0 {
		return nil, fmt.Errorf("webhook: TELEGRAM_WEBHOOK_SECRET contains a character Telegram rejects at index %d; allowed: A-Z a-z 0-9 _ -", i)
	}
	if cfg.OwnerID == 0 {
		return nil, errors.New("webhook: TELEGRAM_OWNER_ID is required: it is the only authorized sender")
	}
	if cfg.Executor == nil || cfg.Sender == nil {
		return nil, errors.New("webhook: an executor and a sender are required")
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &Handler{
		secret:   []byte(secret),
		ownerID:  cfg.OwnerID,
		executor: cfg.Executor,
		sender:   cfg.Sender,
		log:      log,
	}, nil
}

// ServesHTTP reports whether this handler may back the public webhook route.
//
// A handler built for polling with no secret must never be routed: the secret
// comparison would match a request that sends no header at all, which is a
// total authentication bypass. Callers register the route only when this is
// true, so the unsafe combination has no reachable path rather than a guarded
// one.
func (h *Handler) ServesHTTP() bool { return len(h.secret) > 0 }

// Fingerprint is the first 8 hex chars of sha256(secret): enough to confirm at a
// glance which secret is loaded, not enough to reconstruct it. The secret itself
// never reaches a log.
func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
	return hex.EncodeToString(sum[:])[:8]
}

// Handle serves one update.
//
// It answers 200 on every path, including rejection, malformed input and a
// failed reply. A non-2xx makes Telegram redeliver the same update, which
// amplifies attacker traffic and can duplicate a state mutation. The only 500
// that can escape is the Recovery middleware's, so this function is written to
// not panic: every pointer it follows is nil-checked first.
func (h *Handler) Handle(c *gin.Context) {
	// Authentication first, before the body is touched. Headers arrive before
	// the body, so an unauthenticated oversized POST is refused at near-zero
	// cost instead of being buffered first.
	got := []byte(c.GetHeader(secretHeader))
	if subtle.ConstantTimeCompare(got, h.secret) != 1 {
		// Neither the expected nor the received secret is logged.
		h.log.Warn("webhook: rejected: bad or missing secret token", "ip", c.ClientIP())
		h.ok(c)
		return
	}

	// Cap the body only now that the caller is authenticated.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)

	var u Update
	if err := json.NewDecoder(c.Request.Body).Decode(&u); err != nil {
		// The body is never logged: it carries message text.
		h.log.Warn("webhook: undecodable update", "err", err)
		h.ok(c)
		return
	}

	if !h.authorize(u) {
		h.ok(c)
		return
	}

	text := strings.TrimSpace(u.Message.Text)
	if text == "" {
		// A photo, a sticker, a join event: nothing to run.
		h.ok(c)
		return
	}

	// Answer Telegram before the work: reply delivery is an outbound call to
	// Telegram, and holding the webhook response open for it is what turns a
	// slow API into a redelivery.
	h.ok(c)

	// The request context is cancelled the moment the response is written, so
	// the command and its reply run on a context derived from the server's, not
	// from the request.
	h.Dispatch(context.WithoutCancel(c.Request.Context()), u)
}

// Dispatch authorizes an update and runs it, with no HTTP coupling.
//
// It is the whole trust boundary minus the transport's own authentication: the
// webhook adds a secret-token check because anyone can POST to a public URL,
// whereas long polling pulls updates over a connection the bot itself opened to
// Telegram and so has no impostor to exclude. Both arrive here, and from here
// on the sender check is identical — being the only authorized user is decided
// in exactly one place, [Handler.authorize].
func (h *Handler) Dispatch(ctx context.Context, u Update) {
	if !h.authorize(u) {
		return
	}
	text := strings.TrimSpace(u.Message.Text)
	if text == "" {
		return
	}
	h.run(ctx, text)
}

// authorize is the deny-by-default sender check. "Allow" is the single narrow
// branch at the end; every other shape returns false.
func (h *Handler) authorize(u Update) bool {
	switch {
	case u.Message == nil:
		// A channel post, an edit, a callback query, a poll answer: this
		// package acts on message only.
		h.log.Debug("webhook: rejected: update carries no message")
		return false

	case u.Message.From == nil:
		// Channel posts and some automatic forwards have no from at all.
		// Dereferencing it would panic, which Recovery turns into a 500, which
		// makes Telegram retry, which panics again.
		h.log.Warn("webhook: rejected: message has no sender")
		return false

	case u.Message.SenderChat != nil:
		// An anonymous group admin and a linked-channel auto-forward both put a
		// FAKE user in from — for anonymous admins it is the group itself, and
		// for forwards it is a service account. sender_chat is the real origin,
		// so its mere presence means from cannot be trusted as an identity.
		h.log.Warn("webhook: rejected: message came from a chat, not a user",
			"sender_chat", u.Message.SenderChat.ID)
		return false

	case u.Message.From.ID != h.ownerID:
		h.log.Warn("webhook: rejected: sender is not the owner", "from", u.Message.From.ID)
		return false
	}
	return true
}

// run parses, executes and answers. A parse error is a normal reply: it is the
// answer the owner asked for. Only a store failure is logged as an error; the
// caller has already answered the transport by the time this runs.
func (h *Handler) run(ctx context.Context, text string) {
	var reply string
	cmd, err := command.Parse(text)
	switch {
	case err != nil:
		reply = err.Error()
	default:
		out, execErr := h.executor.Execute(ctx, cmd)
		if execErr != nil {
			// A database failure. The command text is not logged.
			h.log.Error("webhook: command failed", "kind", cmd.Kind, "err", execErr)
			reply = "Something went wrong running that command."
		} else {
			reply = out
		}
	}

	// Reply goes through command.Reply so a hostile rule name echoed back cannot
	// render as live markup or produce an unbalanced tag: Telegram answers HTML
	// it cannot parse with a 400, which would break the owner's own alerts.
	//
	// Batched the same way scrape alerts are: a /watch list over a large rule
	// set exceeds Telegram's 4096-byte message limit, and sent as one message
	// the whole reply would be rejected and the owner would see silence. The
	// paragraphs Execute emits (one block per rule) are the batch items.
	items := strings.Split(reply, "\n\n")
	for i, it := range items {
		items[i] = command.Reply(chat.TelegramRenderer{}, it)
	}
	// A failed send skips to the next message rather than dropping the rest:
	// a partial reply with a gap beats silently losing everything after the
	// first hiccup. Same policy as the runner's alert delivery.
	for _, msg := range notify.Batch(items) {
		if err := h.sender.Send(ctx, msg); err != nil {
			h.log.Error("webhook: reply not delivered", "err", err)
		}
	}
}

// ok writes the 200 Telegram needs to consider the update delivered, once.
func (h *Handler) ok(c *gin.Context) {
	if c.Writer.Written() {
		return
	}
	c.String(http.StatusOK, "ok")
}
