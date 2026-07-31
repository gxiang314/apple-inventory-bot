package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// --- test doubles -----------------------------------------------------------

// fakeNotifier records what would have gone to Telegram.
type fakeNotifier struct {
	sent []string
	err  error
}

func (f *fakeNotifier) Send(_ context.Context, msg string) error {
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, msg)
	return nil
}

func (f *fakeNotifier) joined() string { return strings.Join(f.sent, "\n---\n") }

// fakeFetcher serves a scripted sequence of scrape results, one per RunOnce.
// backfilled records, per call, the products handed to Backfill — that is how a
// test proves backfill ran and what it saw.
type fakeFetcher struct {
	calls   []fetchResult
	n       int
	memByID map[string]string // part number -> RAM the detail page would report

	backfilled [][]apple.Product
}

type fetchResult struct {
	products []apple.Product
	err      error
}

func (f *fakeFetcher) Fetch(context.Context, string) ([]apple.Product, error) {
	if f.n >= len(f.calls) {
		return nil, errors.New("fakeFetcher: no scripted result for this call")
	}
	r := f.calls[f.n]
	f.n++
	// Copy so the runner's mutations never leak back into the script.
	out := append([]apple.Product(nil), r.products...)
	return out, r.err
}

func (f *fakeFetcher) Backfill(_ context.Context, products []apple.Product) []apple.Product {
	f.backfilled = append(f.backfilled, append([]apple.Product(nil), products...))
	for i := range products {
		if products[i].Mem == "" {
			products[i].Mem = f.memByID[products[i].PartNumber]
		}
	}
	return products
}

// --- helpers ----------------------------------------------------------------

func product(part string, price float64) apple.Product {
	return apple.Product{
		PartNumber: part,
		Title:      "MacBook Pro 14 " + part,
		Model:      "macbookpro",
		Screen:     "14inch",
		Mem:        "24gb",
		Disk:       "1tb",
		Price:      price,
		Currency:   "TWD",
		URL:        "https://www.apple.com/tw/shop/product/" + part,
	}
}

// watchRule matches the products above; expect 50000 with a 10% deal threshold
// and a 10% silence ceiling.
func watchRule() config.Rule {
	return config.Rule{
		Name:   "mbp14",
		Model:  "macbookpro",
		Screen: "14inch",
		Mem:    []string{"24gb"},
		Expect: 50000,
		Under:  10,
		Over:   10,
	}
}

// newRunner wires a Runner onto a per-test in-memory database. Never a file on
// disk: the suite must leave the working tree untouched.
func newRunner(t *testing.T, f *fakeFetcher, n *fakeNotifier, rules []config.Rule) (*Runner, *store.Store, *time.Time) {
	t.Helper()

	st, err := store.Open(store.OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	now := time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)
	clock := &now

	r := &Runner{
		Store:    st,
		Fetcher:  f,
		Notifier: n,
		Rules:    rules,
		ListURL:  "https://www.apple.com/tw/shop/refurbished/mac",
		Now:      func() time.Time { return *clock },
		Tuning:   DefaultTuning(),
	}
	return r, st, clock
}

// runOnce advances the fake clock a minute per cycle, mirroring the cron. A
// returned error is expected on a failed scrape and is the caller's business,
// not a test failure.
func runOnce(t *testing.T, r *Runner, clock *time.Time) {
	t.Helper()
	_ = r.RunOnce(context.Background())
	*clock = clock.Add(time.Minute)
}

// countListed counts "newly listed" alerts naming title, ignoring the SOLD
// notice, which repeats the same title.
func countListed(sent []string, title string) int {
	n := 0
	for _, m := range sent {
		for _, block := range strings.Split(m, "\n\n") {
			if strings.Contains(block, title) && !strings.HasPrefix(block, "SOLD") {
				n++
			}
		}
	}
	return n
}

// --- tests ------------------------------------------------------------------

func TestRunOnceParseFailures(t *testing.T) {
	tests := []struct {
		name string
		// errs is the scripted per-cycle fetch outcome; nil means a good scrape
		// returning one product.
		errs []error
		// wantAlerts is how many parse-failure alerts should have been sent in
		// total after all cycles.
		wantAlerts int
	}{
		{
			name:       "two consecutive failures stay quiet",
			errs:       []error{apple.ErrNoGrid, apple.ErrNoGrid},
			wantAlerts: 0,
		},
		{
			name:       "the alert fires exactly on the third consecutive failure",
			errs:       []error{apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid},
			wantAlerts: 1,
		},
		{
			name:       "a fourth failure keeps counting without re-alerting",
			errs:       []error{apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid},
			wantAlerts: 1,
		},
		{
			name:       "a transport error counts the same as a missing grid",
			errs:       []error{errors.New("dial tcp: timeout"), errors.New("dial tcp: timeout"), errors.New("dial tcp: timeout")},
			wantAlerts: 1,
		},
		{
			name: "a success resets the counter so the next two failures stay quiet",
			// fail, succeed, fail, fail
			errs:       []error{apple.ErrNoGrid, apple.ErrNoGrid, nil, apple.ErrNoGrid, apple.ErrNoGrid},
			wantAlerts: 0,
		},
		{
			name: "after a reset the alert fires again on a fresh third failure",
			errs: []error{
				apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid, nil,
				apple.ErrNoGrid, apple.ErrNoGrid, apple.ErrNoGrid,
			},
			wantAlerts: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a scrape sequence of failures and successes
			f := &fakeFetcher{}
			for _, e := range tt.errs {
				if e != nil {
					f.calls = append(f.calls, fetchResult{err: e})
					continue
				}
				f.calls = append(f.calls, fetchResult{products: []apple.Product{product("MXYZ1", 45000)}})
			}
			n := &fakeNotifier{}
			r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

			// When every cycle has run
			for range tt.errs {
				runOnce(t, r, clock)
			}

			// Then the parse-failure alert fired exactly the expected number of times
			got := 0
			for _, m := range n.sent {
				if strings.Contains(m, "times in a row") {
					got++
				}
			}
			if got != tt.wantAlerts {
				t.Errorf("got %d parse-failure alerts, want %d\nsent:\n%s", got, tt.wantAlerts, n.joined())
			}
		})
	}
}

func TestParseFailureNeverDelists(t *testing.T) {
	// Given a product that has been seen once
	f := &fakeFetcher{calls: []fetchResult{
		{products: []apple.Product{product("MXYZ1", 45000)}},
		{err: apple.ErrNoGrid},
		{err: apple.ErrNoGrid},
		{err: apple.ErrNoGrid},
		{err: apple.ErrNoGrid},
	}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Guards 2 and 3 are disabled so neither can be what protects the listing:
	// a failed fetch must return before any delisting logic is reached, on its
	// own. With them armed this test would pass even if the failure path fell
	// through to delisting.
	r.Tuning.MaxVanishRatio = 1.1
	r.Tuning.DelistAfterMisses = 1

	// When four consecutive scrapes fail to parse
	for range f.calls {
		runOnce(t, r, clock)
	}

	// Then the listing was never touched: still active, never missed
	l, err := st.Get(context.Background(), "MXYZ1")
	if err != nil {
		t.Fatalf("get listing: %v", err)
	}
	if l.DelistedAt != nil {
		t.Errorf("listing was delisted on parse failures, want untouched")
	}
	if l.MissCount != 0 {
		t.Errorf("got miss_count %d, want 0 — parse failures must not count as misses", l.MissCount)
	}
	if strings.Contains(n.joined(), "SOLD") {
		t.Errorf("sent a delist notification during a parse failure:\n%s", n.joined())
	}
}

func TestZeroProductsSkipsDelisting(t *testing.T) {
	// Given a tracked product, and then scrapes that parse but yield nothing
	f := &fakeFetcher{calls: []fetchResult{
		{products: []apple.Product{product("MXYZ1", 45000)}},
		{products: []apple.Product{}},
		{products: []apple.Product{}},
		{products: []apple.Product{}},
		{products: []apple.Product{}},
	}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Guard 2 is disabled for this test. Zero products present always means a
	// 100% vanish ratio, so with guard 2 armed it would catch this case too and
	// the test would pass even if guard 1 did not exist. Lifting the ratio above
	// 1.0 makes guard 1 the only thing that can prevent delisting here.
	r.Tuning.MaxVanishRatio = 1.1
	r.Tuning.DelistAfterMisses = 1

	// When all cycles have run
	for range f.calls {
		runOnce(t, r, clock)
	}

	// Then guard 1 treated the empty result as a scrape failure: no delisting
	l, err := st.Get(context.Background(), "MXYZ1")
	if err != nil {
		t.Fatalf("get listing: %v", err)
	}
	if l.MissCount != 0 || l.DelistedAt != nil {
		t.Errorf("got miss_count %d delisted %v, want 0 and nil — an empty grid is a scrape failure", l.MissCount, l.DelistedAt)
	}
}

func TestMassVanishSkipsDelisting(t *testing.T) {
	// Given four tracked products
	all := []apple.Product{
		product("P1", 45000), product("P2", 45000), product("P3", 45000), product("P4", 45000),
	}
	// When more than half of them vanish at once, repeatedly
	f := &fakeFetcher{calls: []fetchResult{
		{products: all},
		{products: all[:1]},
		{products: all[:1]},
		{products: all[:1]},
		{products: all[:1]},
	}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Guard 3 is disabled so it cannot be what saves these rows: a single miss
	// would delist immediately if guard 2 let the run through.
	r.Tuning.DelistAfterMisses = 1

	for range f.calls {
		runOnce(t, r, clock)
	}

	// Then guard 2 skipped delisting entirely: the missing three are untouched
	for _, part := range []string{"P2", "P3", "P4"} {
		l, err := st.Get(context.Background(), part)
		if err != nil {
			t.Fatalf("get %s: %v", part, err)
		}
		if l.MissCount != 0 || l.DelistedAt != nil {
			t.Errorf("%s: got miss_count %d delisted %v, want untouched — 75%% vanishing is a scrape problem",
				part, l.MissCount, l.DelistedAt)
		}
	}
}

func TestSingleDisappearanceDelistsAfterThreeMisses(t *testing.T) {
	tests := []struct {
		name        string
		absentRuns  int  // cycles where P4 is missing, after the first full scrape
		wantDelist  bool // P4 should be delisted by the end
		wantReturns bool // P4 comes back for one cycle before the threshold
	}{
		{name: "two misses are not enough to delist", absentRuns: 2, wantDelist: false},
		{name: "the third consecutive miss delists", absentRuns: 3, wantDelist: true},
		{name: "a reappearance before the threshold resets the count", absentRuns: 2, wantReturns: true, wantDelist: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given four tracked products, so one vanishing is only 25%
			all := []apple.Product{
				product("P1", 45000), product("P2", 45000), product("P3", 45000), product("P4", 45000),
			}
			present := all[:3]

			f := &fakeFetcher{calls: []fetchResult{{products: all}}}
			for i := 0; i < tt.absentRuns; i++ {
				f.calls = append(f.calls, fetchResult{products: present})
			}
			if tt.wantReturns {
				// Comes back, then goes missing twice more — still under the threshold.
				f.calls = append(f.calls,
					fetchResult{products: all},
					fetchResult{products: present},
					fetchResult{products: present},
				)
			}

			n := &fakeNotifier{}
			r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

			// When every cycle has run
			for range f.calls {
				runOnce(t, r, clock)
			}

			// Then P4's delisted state matches the threshold rule
			l, err := st.Get(context.Background(), "P4")
			if err != nil {
				t.Fatalf("get P4: %v", err)
			}
			if got := l.DelistedAt != nil; got != tt.wantDelist {
				t.Errorf("got delisted=%v (miss_count %d), want delisted=%v", got, l.MissCount, tt.wantDelist)
			}
		})
	}
}

func TestDelistNotificationOnlyForDeals(t *testing.T) {
	tests := []struct {
		name       string
		price      float64
		wantNotify bool
	}{
		// 50000 expected, 10% under => 45000 or less is a deal.
		{name: "a machine that was a deal is mourned when it sells", price: 44000, wantNotify: true},
		{name: "a machine at a normal price sells silently", price: 49000, wantNotify: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given four tracked products, one of them the machine under test
			all := []apple.Product{
				product("P1", 49000), product("P2", 49000), product("P3", 49000), product("SUBJ", tt.price),
			}
			present := all[:3]
			f := &fakeFetcher{calls: []fetchResult{
				{products: all},
				{products: present},
				{products: present},
				{products: present},
			}}
			n := &fakeNotifier{}
			r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

			// When it disappears for three consecutive scrapes
			for range f.calls {
				runOnce(t, r, clock)
			}

			// Then only a former deal produces a SOLD notice
			got := strings.Contains(n.joined(), "SOLD")
			if got != tt.wantNotify {
				t.Errorf("got SOLD notice=%v, want %v\nsent:\n%s", got, tt.wantNotify, n.joined())
			}
		})
	}
}

func TestListedNotification(t *testing.T) {
	tests := []struct {
		name string
		// prices per cycle for the single tracked product
		prices []float64
		// wantListed is how many "listed" alerts (messages naming the title)
		// should have been sent across all cycles.
		wantListed int
	}{
		{
			name:       "a newly listed matching product is notified once",
			prices:     []float64{45000},
			wantListed: 1,
		},
		{
			name:       "a product that stays listed is not re-notified",
			prices:     []float64{45000, 45000, 45000, 44000},
			wantListed: 1,
		},
		{
			name:       "a product above the ceiling is never notified",
			prices:     []float64{60000, 60000},
			wantListed: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a matching product seen at the given prices
			f := &fakeFetcher{}
			for _, p := range tt.prices {
				f.calls = append(f.calls, fetchResult{products: []apple.Product{product("MXYZ1", p)}})
			}
			n := &fakeNotifier{}
			r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

			// When every cycle has run
			for range tt.prices {
				runOnce(t, r, clock)
			}

			// Then the listed alert count matches
			got := countListed(n.sent, "MacBook Pro 14 MXYZ1")
			if got != tt.wantListed {
				t.Errorf("got %d listed alerts, want %d\nsent:\n%s", got, tt.wantListed, n.joined())
			}
		})
	}
}

func TestRelistedProductIsNotifiedAgain(t *testing.T) {
	// Given a product that is delisted after three misses
	all := []apple.Product{
		product("P1", 49000), product("P2", 49000), product("P3", 49000), product("SUBJ", 44000),
	}
	present := all[:3]
	f := &fakeFetcher{calls: []fetchResult{
		{products: all},
		{products: present},
		{products: present},
		{products: present},
		// When Apple puts it back on the grid
		{products: all},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	for range f.calls {
		runOnce(t, r, clock)
	}

	// Then it is announced as listed a second time
	if got := countListed(n.sent, "MacBook Pro 14 SUBJ"); got != 2 {
		t.Errorf("got %d listed alerts for the relisted product, want 2\nsent:\n%s", got, n.joined())
	}
}

func TestUnmatchedProductsAreIgnored(t *testing.T) {
	// Given a product no rule matches
	odd := product("IPAD1", 20000)
	odd.Model = "ipadpro"
	f := &fakeFetcher{calls: []fetchResult{{products: []apple.Product{odd}}}}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// When a cycle runs
	runOnce(t, r, clock)

	// Then it was neither notified nor tracked
	if len(n.sent) != 0 {
		t.Errorf("notified about an unmatched product:\n%s", n.joined())
	}
	if _, err := st.Get(context.Background(), "IPAD1"); err == nil {
		t.Errorf("an unmatched product was written to the listing table")
	}
}

func TestBackfillHappensBeforeMatching(t *testing.T) {
	// Given a tile whose grid JSON omits tsMemorySize, and a rule that requires
	// 24gb. match.Matches never matches an empty Mem, so this product can only
	// match if backfill filled it in BEFORE matching — the ordering bug the old
	// main.go had (it backfilled after filtering) would fail this test.
	p := product("MXYZ1", 45000)
	p.Mem = ""
	f := &fakeFetcher{
		calls:   []fetchResult{{products: []apple.Product{p}}},
		memByID: map[string]string{"MXYZ1": "24gb"},
	}
	n := &fakeNotifier{}
	r, st, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// When a cycle runs
	runOnce(t, r, clock)

	// Then backfill saw the unfiltered product with its RAM still blank
	if len(f.backfilled) != 1 {
		t.Fatalf("Backfill was called %d times, want exactly 1 per cycle", len(f.backfilled))
	}
	if got := f.backfilled[0]; len(got) != 1 || got[0].Mem != "" {
		t.Fatalf("Backfill got %+v, want the raw product with an empty Mem", got)
	}
	// And the mem-constrained rule matched, so it was tracked and notified
	l, err := st.Get(context.Background(), "MXYZ1")
	if err != nil {
		t.Fatalf("backfilled product was not tracked: %v", err)
	}
	if l.SpecKey != "macbookpro||14inch|24gb|1tb" {
		t.Errorf("got spec key %q, want the backfilled RAM in it", l.SpecKey)
	}
	if !strings.Contains(n.joined(), "RAM 24gb") {
		t.Errorf("backfilled product was not notified with its RAM:\n%s", n.joined())
	}
}

func TestIsLowestIsComputedByTheRunner(t *testing.T) {
	// Given the same spec bucket seen several times — enough distinct machines
	// to clear notify.MinHistorySamples, since below that the message says
	// nothing about history at all — ending with one cheaper than the rest and
	// one dearer. (store.PriceBand documents that it always reports
	// IsLowest=false, so a true verdict can only come from the runner.)
	f := &fakeFetcher{calls: []fetchResult{
		{products: []apple.Product{product("SEED1", 46000)}},
		{products: []apple.Product{product("SEED1", 46000), product("SEED2", 47000)}},
		{products: []apple.Product{
			product("SEED1", 46000), product("SEED2", 47000), product("CHEAP", 44000),
		}},
		{products: []apple.Product{
			product("SEED1", 46000), product("SEED2", 47000),
			product("CHEAP", 44000), product("DEARER", 45000),
		}},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// When both cycles have run
	for range f.calls {
		runOnce(t, r, clock)
	}

	// Then each product's own alert carries the right history verdict: the
	// first is the window low, the later dearer one explicitly is not.
	blocks := map[string]string{}
	for _, m := range n.sent {
		for _, b := range strings.Split(m, "\n\n") {
			switch {
			case strings.Contains(b, "MacBook Pro 14 CHEAP"):
				blocks["CHEAP"] = b
			case strings.Contains(b, "MacBook Pro 14 DEARER"):
				blocks["DEARER"] = b
			}
		}
	}

	if got := blocks["CHEAP"]; !strings.Contains(got, "90-day low (") {
		t.Errorf("the cheapest sighting was not reported as the window low:\n%s", got)
	}
	dearer := blocks["DEARER"]
	if dearer == "" {
		t.Fatalf("the dearer product was never notified:\n%s", n.joined())
	}
	if !strings.Contains(dearer, "not the lowest") {
		t.Errorf("a product above the window low claimed to be the low:\n%s", dearer)
	}
	if !strings.Contains(dearer, "NT$44,000") {
		t.Errorf("the dearer product did not quote the actual window low:\n%s", dearer)
	}
}

func TestNotificationsAreBatchedUnderTelegramsLimit(t *testing.T) {
	// Given more matching products than fit in one Telegram message
	var many []apple.Product
	for i := 0; i < 60; i++ {
		p := product(fmt.Sprintf("P%02d", i), 45000)
		p.Title = strings.Repeat("MacBook Pro 14 inch M4 Pro ", 4) + p.PartNumber
		many = append(many, p)
	}
	f := &fakeFetcher{calls: []fetchResult{{products: many}}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// When the cycle runs
	runOnce(t, r, clock)

	// Then it went out as several messages, each within the limit
	if len(n.sent) < 2 {
		t.Errorf("got %d messages for 60 products, want them split across several", len(n.sent))
	}
	for i, m := range n.sent {
		if len(m) > 4096 {
			t.Errorf("message %d is %d bytes, over Telegram's 4096 limit", i, len(m))
		}
	}
}
