// Package runner owns one scrape cycle: fetch, match, record, notify, delist.
//
// It lives here rather than in func main so every branch is unit-testable —
// the delisting guards especially, since getting them wrong means either
// silently missing a sale or spamming the user with a hundred false "SOLD"
// notices the first time Apple changes their markup.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
	"github.com/gxiang314/apple-inventory-bot/internal/notify"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// Fetcher is the slice of *apple.Client the runner needs. Narrow on purpose:
// tests script scrape results without an HTTP server, and Backfill being part
// of the seam is what lets a test prove it runs before matching.
type Fetcher interface {
	Fetch(ctx context.Context, listURL string) ([]apple.Product, error)
	Backfill(ctx context.Context, products []apple.Product) []apple.Product
}

// Notifier delivers one rendered message. *notify.Telegram satisfies it.
type Notifier interface {
	Send(ctx context.Context, msg string) error
}

// Tuning is the set of thresholds that decide when the runner distrusts its own
// input. Defaults match .env.example.
type Tuning struct {
	HistoryWindowDays   int     // price-history window for the band
	DelistAfterMisses   int     // consecutive scrapes missing before a product counts as sold
	MaxVanishRatio      float64 // fraction of active listings that may vanish at once
	ParseFailAlertAfter int     // consecutive parse failures before warning the user
}

// DefaultTuning returns the shipped defaults.
func DefaultTuning() Tuning {
	return Tuning{
		HistoryWindowDays:   90,
		DelistAfterMisses:   3,
		MaxVanishRatio:      0.5,
		ParseFailAlertAfter: 3,
	}
}

// RuleSource is where a cycle gets its rules. *store.Store satisfies it, which
// is the production wiring: the database is the source of truth since chat
// commands can edit rules, so the runner asks for them rather than holding a
// slice something else mutates underneath it.
type RuleSource interface {
	Rules(ctx context.Context) ([]config.Rule, error)
}

// Runner holds everything one cycle needs. RunOnce guards itself against
// overlap — a tick arriving while the previous cycle is still running is
// skipped, not queued — and the rules and status fields may be written from
// other goroutines.
type Runner struct {
	Store    *store.Store
	Fetcher  Fetcher
	Notifier Notifier

	// Renderer turns a product or a listing into the text one platform expects.
	// Nil means Telegram HTML, which is what the shipped Notifier posts. A Line
	// or Slack notifier is paired with its own renderer here: the two must agree,
	// and only the caller wiring them knows which pair is correct. Holding it as
	// a field rather than a package default is what makes that pairing possible.
	Renderer chat.Renderer

	// Rules is the static rule set, used when RuleSource is nil. Callers may
	// set it at construction; after that it must only be read or written
	// through snapshotRules and SetRules, which hold rulesMu.
	Rules []config.Rule

	ListURL string
	Now     func() time.Time
	Tuning  Tuning
	Log     *slog.Logger

	// busy rejects overlapping cycles. The cron library starts every tick on
	// its own goroutine, so a cycle outliving the interval would otherwise run
	// concurrently with the next one — racing on the fields below and double-
	// counting misses toward delisting.
	busy atomic.Bool

	// consecutiveFails counts scrapes in a row that produced nothing usable.
	// alerted keeps the warning to once per outage: past the threshold the
	// count keeps climbing but the user is not told again until a success
	// resets both.
	consecutiveFails int
	alerted          bool

	// currency is the last one seen on the grid. Sold notices are built from
	// stored rows, which do not carry a currency — the bot watches one store at
	// a time, so the currency from the most recent scrape is the right one. It
	// only matters for the first delisting after a restart, before any scrape
	// has landed; notify falls back to the default store's currency there.
	currency string

	// statusMu guards the two fields behind the HTTP status endpoint. The cron
	// writes them from its own goroutine while the handler reads them from
	// another. The rules behind rulesMu are shared the same way — chat commands
	// arrive on the HTTP goroutine and rewrite them while a cycle may be
	// running. Everything else is touched only by RunOnce, which the cron
	// serializes.
	statusMu    sync.Mutex
	lastCount   int
	lastMessage string

	// rulesMu guards the Rules field above, the fallback set used when
	// RuleSource is nil. RuleSource itself is set once at construction and only
	// read.
	rulesMu sync.RWMutex

	// RuleSource, when set, is consulted once at the top of every cycle. When
	// nil the runner falls back to the rules set by SetRules.
	RuleSource RuleSource
}

// SetRules replaces the fallback rule set. Safe to call from any goroutine, and
// from another goroutine while a cycle is running: the running cycle keeps the
// snapshot it took at its start, and the new set applies from the next one.
func (r *Runner) SetRules(rules []config.Rule) {
	r.rulesMu.Lock()
	defer r.rulesMu.Unlock()
	r.Rules = rules
}

// snapshotRules returns the rules for one whole cycle. Taking it once, at the
// top, is what stops a mid-cycle edit from matching a product against one rule
// set and delisting it against another.
func (r *Runner) snapshotRules(ctx context.Context) ([]config.Rule, error) {
	if r.RuleSource != nil {
		return r.RuleSource.Rules(ctx)
	}
	r.rulesMu.RLock()
	defer r.rulesMu.RUnlock()
	return r.Rules, nil
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// renderer defaults to Telegram HTML, matching the shipped Notifier.
func (r *Runner) renderer() chat.Renderer {
	if r.Renderer != nil {
		return r.Renderer
	}
	return chat.TelegramRenderer{}
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// RunOnce performs one full scrape cycle.
//
// Its returned error is for the caller's log only: a cycle that fails is not
// fatal, the next tick tries again. Everything the user needs to know arrives
// as a notification.
func (r *Runner) RunOnce(ctx context.Context) error {
	if !r.busy.CompareAndSwap(false, true) {
		r.log().Warn("previous cycle still running, skipping this tick")
		return nil
	}
	defer r.busy.Store(false)

	now := r.now()

	// One snapshot for the whole cycle. A rule edited from here on applies to
	// the next cycle — a half-applied set could match a product against one
	// rule and delist it against another.
	rules, err := r.snapshotRules(ctx)
	if err != nil {
		// Rules we cannot read are not rules that vanished. Skipping the cycle
		// leaves listing state alone; carrying on with an empty set would
		// delist the entire catalogue, the same failure the guards below exist
		// to prevent.
		r.log().Error("load rules, skipping cycle", "err", err)
		return err
	}

	products, err := r.Fetcher.Fetch(ctx, r.ListURL)
	if err != nil {
		// A failed fetch says nothing about what is still on the grid, so
		// listing state is left exactly as it was. Touching it here is how a
		// broken scraper turns into a hundred false "SOLD" notices.
		r.recordFailure(ctx, "fetch failed", err)
		return err
	}

	// GUARD 1: a parsed-but-empty grid is a scrape failure, not an empty store.
	// apple.ParseGrid already folds this into ErrNoGrid, but the runner must
	// not depend on that: any fetcher returning zero products means the same
	// thing, and delisting the entire catalogue on it is unrecoverable.
	if len(products) == 0 {
		r.recordFailure(ctx, "grid parsed but yielded zero products", nil)
		return nil
	}

	r.consecutiveFails = 0
	r.alerted = false

	// Backfill BEFORE matching. Apple omits tsMemorySize on roughly a third of
	// tiles, and match.Matches never matches an empty Mem — so filtering first
	// would make every mem-constrained rule blind to a third of the catalogue.
	products = r.Fetcher.Backfill(ctx, products)

	r.setLastCount(len(products))
	if products[0].Currency != "" {
		r.currency = products[0].Currency
	}

	// Presence is about the grid, not about the rules. A machine the user
	// stopped watching is still on sale, so it must count as present — keying
	// this off matches would turn a watch.yml edit into a wave of false "SOLD"
	// notices for machines nobody bought.
	presentParts := make([]string, 0, len(products))
	for _, p := range products {
		presentParts = append(presentParts, p.PartNumber)
	}

	var messages []string

	for _, p := range products {
		rule, ok := match.FirstMatch(p, rules)
		if !ok {
			continue
		}

		// Was it already on the books, and still active? Asked before the
		// sighting is recorded, because RecordSighting resurrects a delisted
		// row — after it, "new" and "back from the dead" look identical.
		// Only "never seen" means new: a transient DB error says nothing about
		// the listing, and treating it as new would re-alert on a known one.
		var isNew bool
		prev, err := r.Store.Get(ctx, p.PartNumber)
		switch {
		case err == nil:
			isNew = prev.DelistedAt != nil
		case errors.Is(err, store.ErrNotFound):
			isNew = true
		default:
			r.log().Error("lookup listing", "part", p.PartNumber, "err", err)
		}

		specKey := match.SpecKey(p)
		if err := r.Store.RecordSighting(ctx, p, specKey, now); err != nil {
			r.log().Error("record sighting", "part", p.PartNumber, "err", err)
			continue
		}

		hist, err := r.Store.PriceBand(ctx, specKey, r.Tuning.HistoryWindowDays, now)
		if err != nil {
			r.log().Error("price band", "spec", specKey, "err", err)
		}
		// The store never claims IsLowest — it has not seen the candidate
		// price. This sighting is already recorded, so Low includes it and
		// "at or below" is the right comparison.
		hist.IsLowest = hist.Beats(p.Price)

		verdict := match.Assess(p, rule, hist)
		if verdict.Band == match.BandDeal {
			if err := r.Store.MarkDeal(ctx, p.PartNumber); err != nil {
				r.log().Error("mark deal", "part", p.PartNumber, "err", err)
			}
		}
		if isNew && verdict.Notify {
			messages = append(messages, r.renderer().Listed(p, verdict))
		}
	}

	r.send(ctx, messages)
	r.delist(ctx, presentParts, now)
	return nil
}

// recordFailure counts a failed scrape and warns the user once when the run of
// failures reaches the alert threshold.
func (r *Runner) recordFailure(ctx context.Context, reason string, err error) {
	r.consecutiveFails++
	r.log().Warn("scrape failed", "reason", reason, "err", err, "consecutive", r.consecutiveFails)

	if r.alerted || r.consecutiveFails < r.Tuning.ParseFailAlertAfter {
		return
	}
	r.alerted = true
	r.send(ctx, []string{r.renderer().ParseFailure(r.consecutiveFails)})
}

// minVanishGuardActive is the smallest tracked set the mass-vanish guard
// applies to. Below it the ratio is meaningless — one machine selling is a
// 100% vanish — and the guard wedged permanently: it returned before misses
// were counted, so a genuinely sold machine was never delisted and no SOLD
// notice ever went out. Tiny sets still get GUARD 1 (an empty grid is a
// failure) and GUARD 3 (consecutive misses), which is what actually protects
// them from a single bad scrape.
const minVanishGuardActive = 3

// delist applies the three guards and reports the machines that sold.
func (r *Runner) delist(ctx context.Context, presentParts []string, now time.Time) {
	// GUARD 2: half the catalogue does not sell out in one cron tick. A vanish
	// that large is the scraper breaking, so nothing is delisted.
	active, err := r.Store.ActiveCount(ctx)
	if err != nil {
		r.log().Error("active count", "err", err)
		return
	}
	// Ask how many TRACKED listings are absent. Subtracting the grid size from
	// the tracked count compares different sets — the grid also carries
	// machines nobody watches — which made this guard compute a negative
	// "missing" and wave through a total wipeout.
	missing, err := r.Store.MissingCount(ctx, presentParts)
	if err != nil {
		r.log().Error("missing count", "err", err)
		return
	}
	if active >= minVanishGuardActive && missing > 0 {
		if ratio := float64(missing) / float64(active); ratio > r.Tuning.MaxVanishRatio {
			r.log().Error("mass vanish, skipping delisting — this is almost certainly a scrape problem",
				"missing", missing, "active", active, "ratio", ratio, "max_ratio", r.Tuning.MaxVanishRatio)
			return
		}
	}

	// GUARD 3: one miss is noise. Only a product absent from several
	// consecutive scrapes is treated as sold.
	if err := r.Store.MarkAbsent(ctx, presentParts); err != nil {
		r.log().Error("mark absent", "err", err)
		return
	}
	gone, err := r.Store.Delist(ctx, r.Tuning.DelistAfterMisses, now)
	if err != nil {
		r.log().Error("delist", "err", err)
		return
	}

	var messages []string
	for _, l := range gone {
		r.log().Info("delisted", "part", l.PartNumber, "title", l.Title, "was_deal", l.WasDeal)
		// Only deals are mourned: the user asked to hear about the ones they
		// missed, not about every machine that ever sold.
		if l.WasDeal {
			messages = append(messages, r.renderer().Delisted(l.Title, l.Price, l.URL, r.currency))
		}
	}
	r.send(ctx, messages)
}

// send batches items into as few Telegram messages as the 4096-byte limit
// allows and delivers them.
func (r *Runner) send(ctx context.Context, items []string) {
	if len(items) == 0 || r.Notifier == nil {
		return
	}
	for _, msg := range notify.Batch(items) {
		if err := r.Notifier.Send(ctx, msg); err != nil {
			r.log().Error("notify", "err", err)
			continue
		}
		r.setLastMessage(msg)
	}
}

func (r *Runner) setLastCount(n int) {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	r.lastCount = n
}

func (r *Runner) setLastMessage(msg string) {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	r.lastMessage = msg
}

// Status is the snapshot behind the HTTP status endpoint. It is called from the
// HTTP goroutine while the cron goroutine is writing, hence the lock.
func (r *Runner) Status() string {
	r.statusMu.Lock()
	defer r.statusMu.Unlock()
	return fmt.Sprintf("Last Checked %d\nLast Message %s\n", r.lastCount, r.lastMessage)
}
