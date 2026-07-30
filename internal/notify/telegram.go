package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TelegramMaxMessage is Telegram's hard limit on sendMessage text length.
const TelegramMaxMessage = 4096

// defaultBaseURL is the real Telegram API host.
const defaultBaseURL = "https://api.telegram.org"

// Telegram sends messages to one chat via the Bot API.
type Telegram struct {
	Token   string
	ChatID  string
	HTTP    *http.Client
	BaseURL string // defaults to defaultBaseURL; overridable for tests
}

// endpoint builds the URL for a Bot API method. The token is part of the path,
// which is exactly why every error derived from a request must be run through
// redact.
func (t *Telegram) endpoint(method string) string {
	base := strings.TrimSpace(t.BaseURL)
	if base == "" {
		base = defaultBaseURL
	}
	return strings.TrimSuffix(base, "/") + "/bot" + t.Token + "/" + method
}

// redact removes the bot token from any string headed for an error or a log.
// Transport errors and API response bodies both echo the request URL, so the
// token would otherwise leak into logs on every failure.
func (t *Telegram) redact(s string) string {
	token := strings.TrimSpace(t.Token)
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "REDACTED")
}

// redactErr wraps err with its token-bearing text scrubbed. It returns a plain
// error rather than wrapping, because the wrapped error's own Error() would
// re-expose the token to anyone calling errors.Unwrap.
func (t *Telegram) redactErr(format string, err error) error {
	return errors.New(t.redact(fmt.Sprintf(format, err)))
}

func (t *Telegram) client() *http.Client {
	if t.HTTP != nil {
		return t.HTTP
	}
	return &http.Client{Timeout: 5 * time.Second}
}

// Send posts msg to the configured chat as HTML, with link previews disabled.
// Non-2xx responses are errors. The bot token never appears in any error.
func (t *Telegram) Send(ctx context.Context, msg string) error {
	if strings.TrimSpace(t.Token) == "" {
		return errors.New("telegram: bot token is missing")
	}
	if strings.TrimSpace(t.ChatID) == "" {
		return errors.New("telegram: chat id is missing")
	}

	form := url.Values{}
	form.Set("chat_id", t.ChatID)
	form.Set("text", msg)
	form.Set("parse_mode", "HTML")
	form.Set("disable_web_page_preview", "true")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint("sendMessage"), strings.NewReader(form.Encode()))
	if err != nil {
		return t.redactErr("telegram: build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := t.client().Do(req)
	if err != nil {
		return t.redactErr("telegram: send: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Cap the body: Telegram errors are short, and an unbounded read of a
		// misbehaving endpoint would land in an error string.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return errors.New(t.redact(fmt.Sprintf("telegram: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))))
	}
	return nil
}

// RegisterWebhook points Telegram at hookURL, where this instance serves
// commands. An empty hookURL does nothing: the operator may have registered the
// URL by hand, or be running behind a tunnel that changes address on every
// restart.
//
// Failure is an error rather than a warning, and the caller is expected to treat
// it as fatal. A bot that believes it is serving commands but was never
// registered — or is still registered to a previous address — looks healthy and
// silently answers nothing, which is worse than not starting.
func (t *Telegram) RegisterWebhook(ctx context.Context, log *slog.Logger, hookURL, secret string) error {
	hookURL = strings.TrimSpace(hookURL)
	if hookURL == "" {
		log.Info("TELEGRAM_WEBHOOK_URL is not set, skipping setWebhook: register the URL yourself")
		return nil
	}
	if strings.TrimSpace(t.Token) == "" {
		return errors.New("TELEGRAM_WEBHOOK_URL is set but TELEGRAM_BOT_TOKEN is empty")
	}

	form := url.Values{}
	form.Set("url", hookURL)
	form.Set("secret_token", secret)
	// Only the one update type this bot acts on, so Telegram does not deliver
	// paths the handler would only reject.
	form.Set("allowed_updates", `["message"]`)
	// A backlog queued while the bot was down is dropped rather than replayed:
	// those commands mutate rules, and re-running a week-old /watch clear on
	// startup is a surprise the owner cannot undo.
	form.Set("drop_pending_updates", "true")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint("setWebhook"), strings.NewReader(form.Encode()))
	if err != nil {
		// The token is in the URL, so no error derived from this request may be
		// surfaced verbatim.
		return errors.New("setWebhook: could not build the request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	// Registration keeps its original 10s budget, twice Send's default: it runs
	// once at startup and its failure is fatal, so a slow answer that would have
	// succeeded must not become a bot that refuses to start.
	client := t.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return t.redactErr("setWebhook: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("setWebhook: telegram answered %d", resp.StatusCode)
	}
	// The URL may carry a secret path segment, so only the host is logged, and
	// the secret token is never logged at all.
	host := hookURL
	if u, err := url.Parse(hookURL); err == nil && u.Host != "" {
		host = u.Host
	}
	log.Info("webhook registered with telegram", "host", host, "dropped_pending", true)
	return nil
}

// Batch joins item strings into as few messages as possible while keeping each
// under Telegram's limit. An individual item is never split across messages;
// one that exceeds the limit on its own is truncated rather than dropped, since
// a truncated alert is still actionable and a dropped one is invisible.
func Batch(items []string) []string {
	const sep = "\n\n"

	var out []string
	var cur strings.Builder

	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}

	for _, it := range items {
		if len(it) > TelegramMaxMessage {
			// Oversized on its own: emit whatever is pending, then this item
			// alone, truncated to fit.
			flush()
			out = append(out, truncate(it, TelegramMaxMessage))
			continue
		}
		if cur.Len() > 0 && cur.Len()+len(sep)+len(it) > TelegramMaxMessage {
			flush()
		}
		if cur.Len() > 0 {
			cur.WriteString(sep)
		}
		cur.WriteString(it)
	}
	flush()
	return out
}

// truncate cuts s to at most max bytes without splitting a UTF-8 rune, so a
// truncated message never contains a broken character.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut]
}

// utf8Start reports whether b begins a UTF-8 rune (i.e. is not a continuation
// byte 0b10xxxxxx).
func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
