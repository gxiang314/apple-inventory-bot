package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// pollTimeout is the long-polling hold: getUpdates keeps the connection open
// this long waiting for a message rather than answering empty immediately. It
// is what makes polling near-instant without hammering the API — one request
// per interval, not one per second.
const pollTimeout = 30 * time.Second

// pollHTTPGrace is added to pollTimeout for the client deadline. The HTTP
// timeout must exceed the server-side hold or every poll would be cancelled by
// its own client the moment Telegram is doing exactly what it was asked to.
const pollHTTPGrace = 15 * time.Second

// pollBackoff is the pause after a failed poll. Telegram being briefly
// unreachable is normal; retrying in a tight loop turns a blip into a flood.
const pollBackoff = 5 * time.Second

// pollFloor is the minimum gap between two polls that acknowledged nothing.
// Pacing is normally the long poll's job, but that is the remote's promise to
// keep: anything that answers immediately without advancing the offset — an
// empty result from a proxy that dropped the timeout, a batch of ids this bot
// cannot read, a server repeating updates it was already told to forget — would
// otherwise spin this loop at thousands of requests a second and earn a
// rate-limit ban. A poll that made progress is never delayed by it.
const pollFloor = 500 * time.Millisecond

// maxPollBody caps the getUpdates response. Same reasoning as the webhook's
// body cap: an unbounded read of a misbehaving endpoint is a memory kill.
const maxPollBody = 4 << 20

// maxUpdateID is the ceiling for a plausible update_id. Telegram's are positive
// and increment one per update, so real values sit far below this; the point of
// the bound is that offset+1 can never overflow into a negative number, which
// would invert the "already handled" check and replay every redelivery.
const maxUpdateID = 1 << 62

// updatesResponse is the getUpdates envelope, narrowed to what is acted on.
// Result stays json.RawMessage so this package never has to know the shape of
// an update — that belongs to whoever handles it.
type updatesResponse struct {
	OK          bool              `json:"ok"`
	Description string            `json:"description"`
	Result      []json.RawMessage `json:"result"`
}

// updateID reads just the offset bookkeeping field out of a raw update.
type updateID struct {
	UpdateID int64 `json:"update_id"`
}

// Poll receives commands by asking Telegram for them, instead of being called.
//
// This is the alternative to a webhook, and the only one available to a bot with
// no public HTTPS address — which is most self-hosted ones. Every connection is
// outbound, so it needs no domain, no port forwarding, no certificate and no
// inbound firewall rule.
//
// It is also the smaller attack surface: a webhook is a public endpoint that
// anyone on the internet can POST to, which is why that path authenticates a
// secret token before it trusts anything. Nothing here is reachable from
// outside, so there is no impostor to exclude — but authorization is a separate
// question from authentication, and handle is still responsible for rejecting
// commands from anyone who is not the owner. Any Telegram user can message a
// bot; being the one who reached it proves nothing.
//
// Poll blocks until ctx is cancelled and only ever returns ctx.Err().
func (t *Telegram) Poll(ctx context.Context, log *slog.Logger, handle func(context.Context, json.RawMessage)) error {
	if strings.TrimSpace(t.Token) == "" {
		return errors.New("telegram: bot token is missing")
	}
	if log == nil {
		log = slog.Default()
	}

	// A webhook and getUpdates are mutually exclusive: while one is registered
	// Telegram answers getUpdates with 409 forever. Clearing it makes starting
	// without TELEGRAM_WEBHOOK_URL mean "poll", even on a bot that was
	// previously registered, rather than silently receiving nothing.
	if err := t.deleteWebhook(ctx); err != nil {
		// Not fatal: the bot may have never had one, and the poll below reports
		// the 409 clearly enough if it really is still registered.
		log.Warn("telegram: could not clear an existing webhook before polling", "err", err)
	}

	log.Info("telegram: polling for commands", "timeout", pollTimeout)

	// offset is Telegram's acknowledgement mechanism: asking for updates from
	// offset N is what deletes everything below N server-side. Without it the
	// same update is returned forever and every command runs on a loop.
	var offset int64

	// Start past whatever is already queued. Those commands were sent while the
	// bot was down, and replaying them on boot — a week-old /watch clear — is a
	// surprise the owner cannot undo. Same policy as the webhook's
	// drop_pending_updates.
	if n, err := t.drainPending(ctx); err != nil {
		log.Warn("telegram: could not drop the pending backlog", "err", err)
	} else if n > 0 {
		offset = n
		log.Info("telegram: dropped commands queued while offline", "through_update_id", n-1)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		updates, err := t.getUpdates(ctx, offset, pollTimeout)
		if err != nil {
			// A cancelled context surfaces here as a transport error; it is a
			// shutdown, not a fault.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Warn("telegram: poll failed, retrying", "err", err, "in", pollBackoff)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pollBackoff):
			}
			continue
		}

		// Progress is measured by the offset, never by how many updates came
		// back. A batch can be non-empty and still move nothing — ids at or
		// below the offset are redeliveries, and ids that cannot be read carry
		// no acknowledgement at all — and treating either as progress is what
		// lets a misbehaving remote drive this loop.
		before := offset
		for _, raw := range updates {
			var id updateID
			if err := json.Unmarshal(raw, &id); err != nil {
				// The raw update is never logged: it carries message text.
				log.Warn("telegram: skipping an update with no usable update_id", "err", err)
				continue
			}
			// A real update_id is a positive, incrementing integer. Anything
			// outside that is malformed, and one value in particular is
			// dangerous: MaxInt64 would make the offset below wrap negative,
			// after which no id is ever "already handled" again and every
			// redelivery replays. Rejecting the range keeps the check below
			// meaningful.
			if id.UpdateID <= 0 || id.UpdateID >= maxUpdateID {
				log.Warn("telegram: ignoring an out-of-range update_id", "update_id", id.UpdateID)
				continue
			}
			// Below the offset means this was already handled and acknowledged;
			// a server repeating it is not a reason to run a rule-mutating
			// command a second time.
			if id.UpdateID < offset {
				log.Warn("telegram: ignoring an update already handled", "update_id", id.UpdateID)
				continue
			}
			offset = id.UpdateID + 1
			// Handled synchronously and before the next poll: commands mutate
			// rules, and running them concurrently would let two /watch edits
			// interleave. The next getUpdates also acknowledges this one, so
			// finishing first is what makes a crash mid-command redeliver it.
			handle(ctx, raw)
		}

		// Nothing was acknowledged, so the next request would ask the same
		// question and — if the remote is repeating itself — get the same
		// answer forever. Pausing here is what bounds that to a slow retry
		// instead of a hot loop, and it covers every shape at once: an empty
		// batch, a batch of unreadable ids, and a batch of redeliveries.
		//
		// The offset is deliberately NOT nudged forward to escape: stepping
		// past an id this bot never understood would silently drop whatever
		// Telegram was trying to deliver, and a real backlog is skipped once at
		// startup by drainPending rather than one id per round trip.
		if offset == before {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pollFloor):
			}
		}
	}
}

// getUpdates asks for everything from offset, waiting up to timeout.
func (t *Telegram) getUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]json.RawMessage, error) {
	form := url.Values{}
	form.Set("offset", strconv.FormatInt(offset, 10))
	form.Set("timeout", strconv.Itoa(int(timeout/time.Second)))
	// Only the update type this bot acts on, matching setWebhook's
	// allowed_updates: no reason to receive paths the handler only rejects.
	form.Set("allowed_updates", `["message"]`)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint("getUpdates"), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, t.redactErr("telegram: build getUpdates request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	// The shared client's short timeout is meant for sendMessage and would abort
	// every long poll, so this one request gets a deadline that outlasts the
	// server-side hold.
	c := *t.client()
	c.Timeout = timeout + pollHTTPGrace

	resp, err := c.Do(req)
	if err != nil {
		return nil, t.redactErr("telegram: getUpdates: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPollBody))
	if err != nil {
		return nil, t.redactErr("telegram: read getUpdates response: %v", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New(t.redact(fmt.Sprintf("telegram: getUpdates status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))))
	}

	var out updatesResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, t.redactErr("telegram: decode getUpdates response: %v", err)
	}
	if !out.OK {
		return nil, errors.New(t.redact("telegram: getUpdates: " + strings.TrimSpace(out.Description)))
	}
	return out.Result, nil
}

// drainPending returns the offset just past the backlog queued while the bot was
// down, or 0 when there is nothing to skip. It asks with timeout=0 so it answers
// immediately with whatever is already waiting rather than blocking.
func (t *Telegram) drainPending(ctx context.Context) (int64, error) {
	updates, err := t.getUpdates(ctx, 0, 0)
	if err != nil {
		return 0, err
	}
	var highest int64
	for _, raw := range updates {
		var id updateID
		if err := json.Unmarshal(raw, &id); err != nil {
			// Nothing to learn from this one, but the readable ids around it
			// still move the offset past the whole backlog: leaving it behind
			// would hand the poll loop a batch it can never acknowledge.
			continue
		}
		// Same range guard as the poll loop: a MaxInt64 id here would wrap the
		// starting offset negative and poison every later comparison.
		if id.UpdateID <= 0 || id.UpdateID >= maxUpdateID {
			continue
		}
		if id.UpdateID >= highest {
			highest = id.UpdateID + 1
		}
	}
	return highest, nil
}

// deleteWebhook clears any registered webhook so getUpdates is allowed to run.
func (t *Telegram) deleteWebhook(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint("deleteWebhook"), nil)
	if err != nil {
		return t.redactErr("telegram: build deleteWebhook request: %v", err)
	}
	resp, err := t.client().Do(req)
	if err != nil {
		return t.redactErr("telegram: deleteWebhook: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return errors.New(t.redact(fmt.Sprintf("telegram: deleteWebhook status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))))
	}
	return nil
}
