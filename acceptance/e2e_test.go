//go:build e2e

package acceptance

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/command"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/runner"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// --- the world the scenarios act on ------------------------------------------

// spyTelegram stands in for the Telegram API. Nothing else about notify is
// faked: the messages it collects are exactly what the real bot would send.
type spyTelegram struct{ sent []string }

func (s *spyTelegram) Send(_ context.Context, msg string) error {
	s.sent = append(s.sent, msg)
	return nil
}

// world is one running bot: a real Runner over a real store, real matching and
// real message rendering. Only the network (an httptest server) and the clock
// are under the test's control.
type world struct {
	runner *runner.Runner
	store  *store.Store
	tg     *spyTelegram
	clock  time.Time
}

// newWorld wires a bot against listURL with the given watch rules.
//
// The database is always in memory, keyed on the test name so parallel or
// repeated tests never share one: an acceptance run must leave no file behind.
func newWorld(t *testing.T, listURL string, rules ...config.Rule) *world {
	t.Helper()

	st, err := store.Open(store.OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("open in-memory store: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	w := &world{
		store: st,
		tg:    &spyTelegram{},
		clock: time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC),
	}
	w.runner = &runner.Runner{
		Store:    st,
		Fetcher:  apple.NewClient(5*time.Second, ""),
		Notifier: w.tg,
		Rules:    rules,
		ListURL:  listURL + "/tw/shop/refurbished/mac",
		Now:      func() time.Time { return w.clock },
		Tuning:   runner.DefaultTuning(),
	}
	return w
}

// runOnce performs one scrape cycle and advances the clock a minute, mirroring
// the shipped cron. A cycle that fails is not a test failure — the bot logs it
// and tries again — so scenarios assert on what the user saw, not on the error.
func (w *world) runOnce(t *testing.T) {
	t.Helper()
	_ = w.runner.RunOnce(context.Background())
	w.clock = w.clock.Add(time.Minute)
}

// runDays performs one cycle per day, which is how a price history accumulates
// distinct observations rather than repeats inside the store's dedup window.
func (w *world) runDays(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		_ = w.runner.RunOnce(context.Background())
		w.clock = w.clock.Add(24 * time.Hour)
	}
}

// joined is everything the user was told, in order.
func (w *world) joined() string { return strings.Join(w.tg.sent, "\n---\n") }

// blockFor returns the single notification block naming title. Messages are
// batched, so one Telegram message can carry several products.
func (w *world) blockFor(title string) string {
	for _, m := range w.tg.sent {
		for _, b := range strings.Split(m, "\n\n") {
			if strings.Contains(b, title) {
				return b
			}
		}
	}
	return ""
}

// countMentions counts notification blocks naming title, excluding the SOLD
// notice, which repeats the same title.
func (w *world) countMentions(title string) int {
	n := 0
	for _, m := range w.tg.sent {
		for _, b := range strings.Split(m, "\n\n") {
			if strings.Contains(b, title) && !strings.HasPrefix(b, "SOLD") {
				n++
			}
		}
	}
	return n
}

// --- the pages Apple serves ---------------------------------------------------

// grid is the real captured refurb page, shared by every scenario.
func grid(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("../testdata/refurb_grid.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return body
}

// gridHandler serves the refurb grid, and any product detail page as a page
// with no memory spec — the default, overridden by detailPages where a
// scenario needs backfill to find something.
func gridHandler(t *testing.T) http.Handler {
	return gridHandlerWithDetails(t, nil)
}

// gridHandlerWithDetails serves the grid at the list URL and, for any other
// path, a product page whose spec bullets carry the RAM named in details
// (keyed by lowercase part number, as it appears in the product URL).
func gridHandlerWithDetails(t *testing.T, details map[string]string) http.Handler {
	body := grid(t)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if strings.Contains(r.URL.Path, "/refurbished/") {
			w.Write(body)
			return
		}
		for part, mem := range details {
			if strings.Contains(r.URL.Path, strings.ToLower(part)) {
				w.Write([]byte(`<html><body><div class="para-list"><p>` + mem + `GB 統一記憶體</p></div></body></html>`))
				return
			}
		}
		w.Write([]byte(`<html><body><div class="para-list"><p>Apple A18 Pro 晶片</p></div></body></html>`))
	})
}

// storefront is a grid server whose page a scenario can change between cycles,
// which is how "a machine sells" and "the scraper breaks" are staged.
type storefront struct {
	mu   sync.Mutex
	body []byte
	code int
}

// newStorefront starts a server showing the full fixture grid.
func newStorefront(t *testing.T) (*storefront, *httptest.Server) {
	t.Helper()
	s := &storefront{body: grid(t), code: http.StatusOK}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		body, code := s.body, s.code
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		if strings.Contains(r.URL.Path, "/refurbished/") {
			w.Write(body)
			return
		}
		w.Write([]byte(`<html><body><div class="para-list"><p>Apple A18 Pro 晶片</p></div></body></html>`))
	}))
	t.Cleanup(srv.Close)
	return s, srv
}

// sell removes a machine's tile from the grid, exactly as Apple does when it
// is bought.
func (s *storefront) sell(t *testing.T, partNumber string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = removeTile(t, s.body, partNumber)
}

// list puts a tile on the grid, as Apple does when new stock arrives.
func (s *storefront) list(t *testing.T, tile map[string]any) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body = editTiles(t, s.body, func(tiles []map[string]any) []map[string]any {
		return append(tiles, tile)
	})
}

// twin builds a tile for a machine identical to an existing one — same model,
// screen, memory and disk, so it lands in the same price-history bucket — but a
// different physical machine: its own part number, price, title and link.
//
// That is exactly what a refurb spec bucket is made of. Every unit is
// one-of-a-kind, so "what does this spec go for" is a question answered by
// several different machines, never by one machine seen repeatedly.
func twin(t *testing.T, page []byte, sourcePart, newPart string, price float64) map[string]any {
	t.Helper()

	var found map[string]any
	editTiles(t, page, func(tiles []map[string]any) []map[string]any {
		for _, tile := range tiles {
			if tile["partNumber"] == sourcePart {
				found = tile
			}
		}
		return tiles
	})
	if found == nil {
		t.Fatalf("fixture has no tile %s to clone", sourcePart)
	}

	clone := maps.Clone(found)
	clone["partNumber"] = newPart
	clone["title"] = newPart + " " + asString(found["title"])
	clone["productDetailsUrl"] = "/tw/shop/product/" + strings.ToLower(strings.ReplaceAll(newPart, "/", ""))
	clone["price"] = map[string]any{
		"currentPrice":  map[string]any{"raw_amount": price},
		"priceCurrency": "TWD",
	}
	return clone
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// serveStatus makes every request answer with code instead of a page.
func (s *storefront) serveStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code = code
}

// serveBody replaces the page served at the list URL.
func (s *storefront) serveBody(body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body, s.code = []byte(body), http.StatusOK
}

// removeTile rewrites the grid bootstrap JSON without the named part number, so
// the page stays byte-for-byte Apple's markup apart from the missing machine.
func removeTile(t *testing.T, page []byte, partNumber string) []byte {
	t.Helper()
	return editTiles(t, page, func(tiles []map[string]any) []map[string]any {
		out := tiles[:0]
		for _, tile := range tiles {
			if tile["partNumber"] != partNumber {
				out = append(out, tile)
			}
		}
		return out
	})
}

// editTiles decodes the bootstrap payload, hands the tiles to fn, and re-encodes
// the page. Going through the real JSON rather than string surgery keeps the
// served page something apple.ParseGrid genuinely has to parse.
func editTiles(t *testing.T, page []byte, fn func([]map[string]any) []map[string]any) []byte {
	t.Helper()

	const prefix = "window.REFURB_GRID_BOOTSTRAP ="
	text := string(page)
	start := strings.Index(text, prefix)
	if start < 0 {
		t.Fatalf("fixture no longer carries %q", prefix)
	}
	end := strings.Index(text[start:], "</script>")
	if end < 0 {
		t.Fatalf("fixture bootstrap script is unterminated")
	}
	end += start

	var payload map[string]any
	raw := strings.TrimSpace(text[start+len(prefix) : end])
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode fixture bootstrap: %v", err)
	}

	var tiles []map[string]any
	for _, x := range payload["tiles"].([]any) {
		tiles = append(tiles, x.(map[string]any))
	}
	payload["tiles"] = fn(tiles)

	edited, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode fixture bootstrap: %v", err)
	}
	return []byte(text[:start+len(prefix)] + " " + string(edited) + text[end:])
}

// --- scenarios ----------------------------------------------------------------

func TestAWatchedMachineIsAnnouncedWithItsPrice(t *testing.T) {
	// Given the refurb grid is serving Apple's real markup
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	// And the user watches 16-inch MacBook Pros with 24GB, expecting NT$80,000
	world := newWorld(t, srv.URL, config.Rule{
		Name:   "mbp16",
		Model:  "macbookpro",
		Screen: "16inch",
		Mem:    []string{"24gb"},
		Expect: 80000,
		Under:  5,
		Over:   10,
	})

	// When a scrape cycle runs
	world.runOnce(t)

	// Then the user is told about it, with its price and specs
	// (Apple's own titles use non-breaking spaces inside "MacBook Pro", so the
	// scenario asserts on the parts of the title that carry no whitespace.)
	msg := world.joined()
	for _, want := range []string{"NT$73,600", "16 吋 MacBook", "銀色 (整修品)", "RAM 24gb", "SSD 512gb", "rule: mbp16"} {
		if !strings.Contains(msg, want) {
			t.Errorf("notification is missing %q:\n%s", want, msg)
		}
	}
}

func TestAMachineOverTheCeilingIsNeverMentioned(t *testing.T) {
	// Given the refurb grid is serving Apple's real markup
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	// And the user watches that same 16-inch MacBook Pro but only wants to hear
	// about it under NT$50,000 — the listed NT$73,600 is 47% over
	world := newWorld(t, srv.URL, config.Rule{
		Name:   "mbp16-bargain-only",
		Model:  "macbookpro",
		Screen: "16inch",
		Expect: 50000,
		Under:  10,
		Over:   10,
	})

	// When a scrape cycle runs
	world.runOnce(t)

	// Then the user hears nothing about it at all
	if got := world.joined(); got != "" {
		t.Errorf("a machine above the ceiling was mentioned:\n%s", got)
	}

	// And it is still tracked, so its price history keeps accumulating
	if _, err := world.store.Get(context.Background(), "FX2T3TA/A"); err != nil {
		t.Errorf("an over-ceiling machine should still be tracked silently: %v", err)
	}
}

func TestAMachineTheUserDoesNotWatchIsIgnored(t *testing.T) {
	// Given the refurb grid is serving Apple's real markup
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	// And the user only watches iMacs with 32GB, which the grid has none of
	world := newWorld(t, srv.URL, config.Rule{
		Name:   "imac32",
		Model:  "imac",
		Mem:    []string{"32gb"},
		Expect: 40000,
	})

	// When a scrape cycle runs
	world.runOnce(t)

	// Then nothing is sent
	if got := world.joined(); got != "" {
		t.Errorf("an unwatched machine produced a notification:\n%s", got)
	}

	// And nothing was written to the listing table — not even the 16GB iMac the
	// rule nearly matched
	if _, err := world.store.Get(context.Background(), "FWUG3TA/A"); err == nil {
		t.Errorf("an unmatched machine was written to the listing table")
	}
}

func TestTheSameMachineIsNotAnnouncedTwice(t *testing.T) {
	// Given the refurb grid is serving Apple's real markup
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	// And the user watches the 16-inch MacBook Pro
	world := newWorld(t, srv.URL, mbp16Rule())

	// When two scrape cycles run and the machine is still listed in both
	world.runOnce(t)
	world.runOnce(t)

	// Then it was announced exactly once
	if got := world.countMentions("16 吋 MacBook"); got != 1 {
		t.Errorf("got %d announcements across two cycles, want 1:\n%s", got, world.joined())
	}
}

// mbp16Rule watches the fixture's one 16-inch MacBook Pro at NT$73,600, with
// NT$80,000 expected: comfortably a deal, comfortably under the ceiling.
func mbp16Rule() config.Rule {
	return config.Rule{
		Name:   "mbp16",
		Model:  "macbookpro",
		Screen: "16inch",
		Mem:    []string{"24gb"},
		Expect: 80000,
		Under:  5,
		Over:   10,
	}
}

func TestAMachineThatSellsIsMournedOnlyIfItWasADeal(t *testing.T) {
	tests := []struct {
		name string
		// expect sets where the user's fair price sits, which is what decides
		// whether the NT$73,600 machine was a deal while it was listed.
		expect    float64
		wantSold  bool
		wantBand  string
		soldPrice string
	}{
		{
			name:      "a machine that was a deal is mourned when it sells",
			expect:    80000,
			wantSold:  true,
			wantBand:  "DEAL",
			soldPrice: "NT$73,600",
		},
		{
			name:     "a machine at a normal price sells silently",
			expect:   74000,
			wantSold: false,
			wantBand: "Normal price",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given the user watches the whole catalogue, priced against what
			// they consider fair for the 16-inch MacBook Pro.
			//
			// The rule is deliberately broad so that several machines are being
			// tracked. One machine selling out of a catalogue of one is a 100%
			// vanish, which the mass-vanish guard rightly refuses to believe —
			// so a narrower rule would stage a scenario the bot is designed
			// never to act on.
			shop, srv := newStorefront(t)
			rule := everythingRule()
			rule.Expect = tt.expect
			rule.Under = 5
			rule.Over = 10
			world := newWorld(t, srv.URL, rule)

			// And it has been seen on the grid and announced
			world.runOnce(t)
			if got := world.blockFor("16 吋 MacBook"); !strings.Contains(got, tt.wantBand) {
				t.Fatalf("the listing alert did not call it %q:\n%s", tt.wantBand, got)
			}

			// When somebody buys it and it drops off the grid for as many scrapes
			// as the bot needs before it believes a disappearance
			shop.sell(t, "FX2T3TA/A")
			for i := 0; i < world.runner.Tuning.DelistAfterMisses; i++ {
				world.runOnce(t)
			}

			// Then the user is told it sold only if it was worth mourning
			gotSold := strings.Contains(world.joined(), "SOLD")
			if gotSold != tt.wantSold {
				t.Errorf("got SOLD notice=%v, want %v\nsent:\n%s", gotSold, tt.wantSold, world.joined())
			}
			if tt.wantSold && !strings.Contains(world.joined(), tt.soldPrice) {
				t.Errorf("the SOLD notice did not quote %s:\n%s", tt.soldPrice, world.joined())
			}

			// And either way the machine is off the books
			l, err := world.store.Get(context.Background(), "FX2T3TA/A")
			if err != nil {
				t.Fatalf("get listing: %v", err)
			}
			if l.DelistedAt == nil {
				t.Errorf("a machine gone for %d scrapes is still marked present", world.runner.Tuning.DelistAfterMisses)
			}
		})
	}
}

func TestAFailedScrapeNeverReportsTheCatalogueAsSold(t *testing.T) {
	tests := []struct {
		name   string
		break_ func(*storefront)
	}{
		{
			name:   "Apple answers with a server error",
			break_: func(s *storefront) { s.serveStatus(http.StatusInternalServerError) },
		},
		{
			name:   "Apple answers with a page that carries no grid",
			break_: func(s *storefront) { s.serveBody(`<html><body><div role="main"><p>維護中</p></div></body></html>`) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given several machines are being watched and tracked
			shop, srv := newStorefront(t)
			world := newWorld(t, srv.URL, everythingRule())

			// The bot's other two safety nets are stood down for this scenario.
			// A total outage means every machine vanishes at once, which the
			// mass-vanish net would catch on its own — so with them armed this
			// scenario would still pass even if a failed scrape went straight on
			// to delisting. Disarmed, only the failure guard can save the
			// catalogue, which is exactly the behaviour under test.
			world.runner.Tuning.MaxVanishRatio = 1.1
			world.runner.Tuning.DelistAfterMisses = 1

			world.runOnce(t)

			before, err := world.store.ActiveCount(context.Background())
			if err != nil {
				t.Fatalf("active count: %v", err)
			}
			if before < 2 {
				t.Fatalf("scenario needs several tracked machines, got %d", before)
			}

			// When the scraper breaks for a long run of cycles — longer than the
			// delisting threshold, so nothing but the failure guard can save them
			tt.break_(shop)
			for i := 0; i < world.runner.Tuning.DelistAfterMisses+3; i++ {
				world.runOnce(t)
			}

			// Then the user is never told anything sold
			if strings.Contains(world.joined(), "SOLD") {
				t.Errorf("a broken scrape reported machines as sold:\n%s", world.joined())
			}

			// And no listing state was damaged: every machine is still present,
			// with no misses recorded against it
			after, err := world.store.ActiveCount(context.Background())
			if err != nil {
				t.Fatalf("active count: %v", err)
			}
			if after != before {
				t.Errorf("got %d active listings after the outage, want %d untouched", after, before)
			}
			l, err := world.store.Get(context.Background(), "FX2T3TA/A")
			if err != nil {
				t.Fatalf("get listing: %v", err)
			}
			if l.MissCount != 0 {
				t.Errorf("got miss_count %d, want 0 — a failed scrape says nothing about what is still listed", l.MissCount)
			}
		})
	}
}

func TestRepeatedScrapeFailuresWarnTheUser(t *testing.T) {
	// Given a working bot
	shop, srv := newStorefront(t)
	world := newWorld(t, srv.URL, everythingRule())
	world.runOnce(t)
	threshold := world.runner.Tuning.ParseFailAlertAfter

	// When Apple's page stops parsing, but not yet often enough to be sure
	shop.serveBody(`<html><body><div role="main"><p>維護中</p></div></body></html>`)
	for i := 0; i < threshold-1; i++ {
		world.runOnce(t)
	}

	// Then the user is not bothered yet — a blip is not a broken scraper
	if strings.Contains(world.joined(), "Could not read Apple's page") {
		t.Errorf("warned after only %d failures, want silence until %d:\n%s", threshold-1, threshold, world.joined())
	}

	// When the failure persists past the threshold
	world.runOnce(t)

	// Then the user is warned, once, in terms they can act on
	warning := world.blockFor("Could not read Apple's page")
	if warning == "" {
		t.Fatalf("no warning after %d consecutive failures:\n%s", threshold, world.joined())
	}
	if !strings.Contains(warning, "Could not read Apple's page") {
		t.Errorf("the warning does not say what broke:\n%s", warning)
	}

	// And it is not repeated on every subsequent failure
	for i := 0; i < 3; i++ {
		world.runOnce(t)
	}
	if got := strings.Count(world.joined(), "Could not read Apple's page"); got != 1 {
		t.Errorf("got %d warnings during one outage, want exactly 1:\n%s", got, world.joined())
	}
}

// everythingRule watches every Mac in the fixture with no price opinion, for
// scenarios about presence rather than price.
func everythingRule() config.Rule {
	return config.Rule{Name: "everything"}
}

func TestPricesAccumulateIntoAHistoryTheUserCanBeToldAbout(t *testing.T) {
	// Given the user watches 16-inch MacBook Pros, one of which is on the grid
	// at NT$73,600
	shop, srv := newStorefront(t)
	world := newWorld(t, srv.URL, mbp16Rule())

	// And over the following days Apple lists two more machines of that exact
	// spec, so the bucket accumulates enough distinct observations to be worth
	// quoting. Samples count distinct part numbers, not scrapes: one machine
	// seen a hundred times is still one data point about what this spec sells
	// for.
	world.runDays(t, 1)
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FSIBLING1/A", 78000))
	world.runDays(t, 1)
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FSIBLING2/A", 76000))
	world.runDays(t, 1)

	// When a cheaper machine of the same spec appears
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FBARGAIN/A", 65000))
	world.runDays(t, 1)

	// Then it is announced as the window low, and says how much evidence stands
	// behind the claim
	bargain := world.blockFor("FBARGAIN")
	if bargain == "" {
		t.Fatalf("the cheaper machine was never announced:\n%s", world.joined())
	}
	if !strings.Contains(bargain, "NT$65,000") {
		t.Errorf("the alert does not quote the bargain price:\n%s", bargain)
	}
	if !strings.Contains(bargain, "90-day low") {
		t.Errorf("the cheapest price ever seen was not called the window low:\n%s", bargain)
	}
	if !strings.Contains(bargain, "(4 samples)") {
		t.Errorf("the window-low claim does not say it rests on all 4 machines seen:\n%s", bargain)
	}
}

func TestWithTooLittleHistoryTheMessageMakesNoHistoricalClaim(t *testing.T) {
	// Given a machine the bot has never seen before, and a second of the same
	// spec — two distinct observations, still one short of what the bot treats
	// as enough evidence to talk about price history
	shop, srv := newStorefront(t)
	world := newWorld(t, srv.URL, mbp16Rule())
	world.runDays(t, 1)
	shop.list(t, twin(t, grid(t), "FX2T3TA/A", "FSIBLING1/A", 78000))

	// When the next scrape runs
	world.runDays(t, 1)

	// Then the newcomer is still announced
	block := world.blockFor("FSIBLING1")
	if block == "" {
		t.Fatalf("the machine was never announced:\n%s", world.joined())
	}

	// And the message makes no claim about price history at all. On this much
	// evidence the bot has nothing honest to say: the first "sample" is always
	// the machine's own sighting, so a confident-sounding low would be the
	// alert comparing a price against itself.
	for _, mustNotSay := range []string{"90-day low", "not the lowest", "sample"} {
		if strings.Contains(block, mustNotSay) {
			t.Errorf("the alert claimed %q on too little history:\n%s", mustNotSay, block)
		}
	}
}

func TestNowReportsWhatIsOnTheGridWithItsAge(t *testing.T) {
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	// exec builds the command executor over the world's store and clock, wired
	// to the same runner the cron drives — the production shape.
	exec := func(w *world, maxAge time.Duration) *command.Executor {
		return &command.Executor{
			Store:   w.store,
			Refresh: w.runner,
			MaxAge:  maxAge,
			Now:     func() time.Time { return w.clock },
		}
	}
	ask := func(t *testing.T, e *command.Executor) string {
		t.Helper()
		cmd, err := command.Parse("/now")
		if err != nil {
			t.Fatalf("Parse(/now): %v", err)
		}
		out, err := e.Execute(context.Background(), cmd)
		if err != nil {
			t.Fatalf("Execute(/now): %v", err)
		}
		return out
	}

	t.Run("reports the machines a cycle just matched", func(t *testing.T) {
		// Given a broad rule and one completed cycle
		world := newWorld(t, srv.URL, config.Rule{Name: "all", Expect: 100000, Over: 100})
		world.runOnce(t)

		// When the owner asks what is on the grid
		reply := ask(t, exec(world, time.Hour))

		// Then the machines from that cycle are listed with real prices
		if !strings.Contains(reply, "NT$73,600") {
			t.Errorf("the M4 Pro machine is missing from /now:\n%s", reply)
		}
		if !strings.Contains(reply, "match") {
			t.Errorf("reply does not head with a match count:\n%s", reply)
		}
		// And the answer carries its own age rather than implying freshness
		if !strings.Contains(reply, "ago") && !strings.Contains(reply, "just now") {
			t.Errorf("reply does not state how old the data is:\n%s", reply)
		}
	})

	t.Run("stale data is refreshed before answering", func(t *testing.T) {
		// Given a cycle that ran, then an hour of silence — longer than the
		// freshness window, so the stored answer can no longer be called "now"
		world := newWorld(t, srv.URL, config.Rule{Name: "all", Expect: 100000, Over: 100})
		world.runOnce(t)
		world.clock = world.clock.Add(time.Hour)

		// When /now is asked with a one-minute window
		reply := ask(t, exec(world, time.Minute))

		// Then it re-scraped rather than serving hour-old prices: the age is
		// reset, not an hour
		if strings.Contains(reply, "1h ago") {
			t.Errorf("/now served hour-old data instead of refreshing:\n%s", reply)
		}
		if !strings.Contains(reply, "NT$73,600") {
			t.Errorf("refreshed reply lost the listings:\n%s", reply)
		}
	})

	t.Run("a bot that has never scraped says so rather than claiming an empty store", func(t *testing.T) {
		// Given a bot that has never completed a cycle, and no refresher
		world := newWorld(t, srv.URL, config.Rule{Name: "all", Expect: 100000, Over: 100})
		e := &command.Executor{Store: world.store, Now: func() time.Time { return world.clock }}

		reply := ask(t, e)

		// Then the reply is about the bot, not about Apple's inventory
		if !strings.Contains(reply, "No check has completed yet") {
			t.Errorf("never-scraped bot implied the store was empty:\n%s", reply)
		}
	})
}

func TestTheChipCanBeFilteredOnEvenThoughAppleDoesNotPublishIt(t *testing.T) {
	// The chip is not one of Apple's grid attributes — it exists only inside the
	// localized title, where the tokens are joined by non-breaking spaces. This
	// walks the whole path: parse the title, store the chip, filter on it.
	srv := httptest.NewServer(gridHandler(t))
	defer srv.Close()

	t.Run("a rule naming the chip matches only that chip", func(t *testing.T) {
		// Given the capture holds both an M4 iMac and an M4 Pro MacBook Pro,
		// and the user wants the M4 Pro machine specifically
		world := newWorld(t, srv.URL, config.Rule{
			Name: "m4pro-only",
			CPU:  []string{"m4pro"},
		})

		// When a scrape cycle runs
		world.runOnce(t)

		// Then the M4 Pro is alerted on
		if block := world.blockFor("NT$73,600"); block == "" {
			t.Errorf("the M4 Pro machine was not matched by cpu=m4pro:\n%s", world.joined())
		}
		// And the plain M4 is not: "m4" must not match "m4pro" as a prefix
		if block := world.blockFor("NT$42,200"); block != "" {
			t.Errorf("cpu=m4pro also matched the plain M4 machine:\n%s", block)
		}
	})

	t.Run("the chip is part of the price-history bucket", func(t *testing.T) {
		// Given a rule broad enough to catch several machines
		world := newWorld(t, srv.URL, config.Rule{Name: "all", Expect: 100000, Over: 100})

		// When a cycle runs
		world.runOnce(t)

		// Then an M4 Pro's history key carries its chip, so it is never averaged
		// against a differently-chipped machine of the same size and memory
		l, err := world.store.Get(context.Background(), "FX2T3TA/A")
		if err != nil {
			t.Fatalf("get listing: %v", err)
		}
		if !strings.Contains(l.SpecKey, "m4pro") {
			t.Errorf("spec key %q does not carry the chip", l.SpecKey)
		}
	})

	t.Run("a Display has no chip and is not excluded by having none", func(t *testing.T) {
		// Given a rule that constrains nothing
		world := newWorld(t, srv.URL, config.Rule{Name: "any", Expect: 100000, Over: 100})

		// When a cycle runs
		world.runOnce(t)

		// Then the Studio Display is still matched: an absent chip is "unknown",
		// and an unconstrained rule constrains nothing
		if block := world.blockFor("NT$53,290"); block == "" {
			t.Errorf("the Display was dropped despite no cpu constraint:\n%s", world.joined())
		}
	})
}

func TestMemoryMissingFromTheGridIsFilledInBeforeRulesAreApplied(t *testing.T) {
	// Given a grid tile that omits its memory size — Apple leaves tsMemorySize
	// off roughly a third of tiles — but whose product page states it
	srv := httptest.NewServer(gridHandlerWithDetails(t, map[string]string{"FHFA4TA/A": "16"}))
	defer srv.Close()

	// And the user watches 13-inch MacBook Neos with 16GB
	world := newWorld(t, srv.URL, config.Rule{
		Name:   "neo16",
		Model:  "macbookneo",
		Screen: "13inch",
		Mem:    []string{"16gb"},
		Expect: 20000,
		Under:  5,
		Over:   10,
	})

	// When a scrape cycle runs
	world.runOnce(t)

	// Then the machine still matched, because its memory was filled in from the
	// product page before the rule was applied
	block := world.blockFor("NT$19,600")
	if block == "" {
		t.Fatalf("a mem-constrained rule missed a tile whose grid RAM was blank:\n%s", world.joined())
	}
	if !strings.Contains(block, "RAM 16gb") {
		t.Errorf("the alert does not carry the backfilled RAM:\n%s", block)
	}

	// And the filled-in memory is what its price history is bucketed under, so
	// the machine shares a bucket with its identically-specced siblings
	l, err := world.store.Get(context.Background(), "FHFA4TA/A")
	if err != nil {
		t.Fatalf("get listing: %v", err)
	}
	if l.SpecKey != "macbookneo|a18pro|13inch|16gb|256gb" {
		t.Errorf("got spec key %q, want the backfilled RAM in it", l.SpecKey)
	}
}
