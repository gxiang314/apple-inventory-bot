package store

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
)

// Every test gets its own uniquely-named shared-cache in-memory database.
// Nothing here ever touches disk — see TestNoFilesOnDisk for the guard.
func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(OpenMemory(t.Name()))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func prod(part string, price float64) apple.Product {
	return apple.Product{
		PartNumber: part,
		Title:      "MacBook Pro 14 " + part,
		Model:      "macbookpro",
		Screen:     "14inch",
		Mem:        "32gb",
		Disk:       "1tb",
		Price:      price,
		Currency:   "TWD",
		URL:        "https://apple.com/tw/shop/product/" + part,
	}
}

var base = time.Date(2026, 7, 30, 12, 0, 0, 0, time.UTC)

func TestRecordSighting(t *testing.T) {
	t.Run("first sighting creates a listing and one price row", func(t *testing.T) {
		// Given an empty store
		s := newStore(t)
		ctx := context.Background()

		// When a product is recorded
		if err := s.RecordSighting(ctx, prod("MX1", 1000), "k1", base); err != nil {
			t.Fatalf("RecordSighting: %v", err)
		}

		// Then it is active and one history sample exists
		n, err := s.ActiveCount(ctx)
		if err != nil {
			t.Fatalf("ActiveCount: %v", err)
		}
		if n != 1 {
			t.Errorf("ActiveCount = %d, want 1", n)
		}
		h, err := s.PriceBand(ctx, "k1", 90, base)
		if err != nil {
			t.Fatalf("PriceBand: %v", err)
		}
		if h.Samples != 1 || h.Low != 1000 {
			t.Errorf("PriceBand = %+v, want Samples 1 Low 1000", h)
		}
	})

	t.Run("re-sighting updates price and last_seen without duplicating the listing", func(t *testing.T) {
		// Given a recorded product
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("MX1", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}

		// When it is seen again a day later at a new price
		later := base.Add(24 * time.Hour)
		if err := s.RecordSighting(ctx, prod("MX1", 900), "k1", later); err != nil {
			t.Fatal(err)
		}

		// Then there is still one listing, now at the new price
		n, _ := s.ActiveCount(ctx)
		if n != 1 {
			t.Errorf("ActiveCount = %d, want 1", n)
		}
		l, err := s.Get(ctx, "MX1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if l.Price != 900 {
			t.Errorf("Price = %v, want 900", l.Price)
		}
		if l.FirstSeen != base.Unix() {
			t.Errorf("FirstSeen = %d, want %d (must not move)", l.FirstSeen, base.Unix())
		}
		if l.LastSeen != later.Unix() {
			t.Errorf("LastSeen = %d, want %d", l.LastSeen, later.Unix())
		}
	})
}

func TestPriceHistoryDedup(t *testing.T) {
	// A 1-minute cron would otherwise write 1440 identical rows a day and make
	// the "samples" count meaningless. Same part + same price within an hour
	// records nothing new.
	tests := []struct {
		name        string
		gap         time.Duration
		secondPrice float64
		wantRows    int
	}{
		{"same price within the hour is not appended", 30 * time.Minute, 1000, 1},
		{"same price after the hour is appended", 61 * time.Minute, 1000, 2},
		{"different price within the hour is appended", 30 * time.Minute, 950, 2},
		{"exactly one hour later is appended", time.Hour, 1000, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a product recorded once
			s := newStore(t)
			ctx := context.Background()
			if err := s.RecordSighting(ctx, prod("MX1", 1000), "k1", base); err != nil {
				t.Fatal(err)
			}

			// When it is recorded again after the gap
			if err := s.RecordSighting(ctx, prod("MX1", tc.secondPrice), "k1", base.Add(tc.gap)); err != nil {
				t.Fatal(err)
			}

			// Then the history has the expected number of rows
			got, err := s.historyRows(ctx, "k1")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.wantRows {
				t.Errorf("history rows = %d, want %d", got, tc.wantRows)
			}
		})
	}
}

func TestPriceBand(t *testing.T) {
	t.Run("window excludes rows older than the window and includes recent ones", func(t *testing.T) {
		// Given one sighting 100 days ago and one 10 days ago
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("OLD", 500), "k1", base.Add(-100*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("NEW", 900), "k1", base.Add(-10*24*time.Hour)); err != nil {
			t.Fatal(err)
		}

		// When the 90-day band is computed
		h, err := s.PriceBand(ctx, "k1", 90, base)
		if err != nil {
			t.Fatal(err)
		}

		// Then only the recent sample counts, so the 500 low is not reported
		if h.Samples != 1 {
			t.Errorf("Samples = %d, want 1", h.Samples)
		}
		if h.Low != 900 {
			t.Errorf("Low = %v, want 900 (the 100-day-old 500 is outside the window)", h.Low)
		}
	})

	t.Run("samples counts distinct part numbers not raw rows", func(t *testing.T) {
		// Given one part observed at three different prices over three days
		s := newStore(t)
		ctx := context.Background()
		for i, p := range []float64{1000, 950, 900} {
			at := base.Add(time.Duration(-i*24) * time.Hour)
			if err := s.RecordSighting(ctx, prod("MX1", p), "k1", at); err != nil {
				t.Fatal(err)
			}
		}

		// When the band is computed
		h, err := s.PriceBand(ctx, "k1", 90, base)
		if err != nil {
			t.Fatal(err)
		}

		// Then it is one sample (one machine), not three rows
		if h.Samples != 1 {
			t.Errorf("Samples = %d, want 1 — three rows are still one machine", h.Samples)
		}
		if h.Low != 900 {
			t.Errorf("Low = %v, want 900", h.Low)
		}
	})

	t.Run("empty window yields zero samples zero low and IsLowest false", func(t *testing.T) {
		// Given a store with no history for the key
		s := newStore(t)

		// When the band is computed
		h, err := s.PriceBand(context.Background(), "nope", 90, base)
		if err != nil {
			t.Fatal(err)
		}

		// Then everything is zero
		if h.Samples != 0 || h.Low != 0 || h.IsLowest {
			t.Errorf("History = %+v, want zero value", h)
		}
	})

	t.Run("IsLowest is always false because the caller decides it", func(t *testing.T) {
		// Given history that a candidate would obviously beat
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("MX1", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}

		// When the band is computed
		h, _ := s.PriceBand(ctx, "k1", 90, base)

		// Then the store leaves IsLowest to the caller
		if h.IsLowest {
			t.Error("IsLowest = true, want false — the store has no candidate price to compare")
		}
	})

	t.Run("other spec keys do not leak into the band", func(t *testing.T) {
		// Given a cheap machine in a different spec bucket
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 100), "other", base); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("B", 900), "k1", base); err != nil {
			t.Fatal(err)
		}

		// When k1's band is computed
		h, _ := s.PriceBand(ctx, "k1", 90, base)

		// Then the cheap other-bucket price is invisible
		if h.Samples != 1 || h.Low != 900 {
			t.Errorf("History = %+v, want Samples 1 Low 900", h)
		}
	})
}

func TestActiveListings(t *testing.T) {
	ctx := context.Background()

	t.Run("returns in-stock listings cheapest first", func(t *testing.T) {
		// Given three machines at different prices
		s := newStore(t)
		for _, p := range []struct {
			part  string
			price float64
		}{{"MID", 50000}, {"CHEAP", 20000}, {"DEAR", 90000}} {
			if err := s.RecordSighting(ctx, prod(p.part, p.price), "k", base); err != nil {
				t.Fatal(err)
			}
		}

		got, err := s.ActiveListings(ctx)
		if err != nil {
			t.Fatalf("ActiveListings: %v", err)
		}

		// Then the best offer leads, because the reply is read top-down
		want := []string{"CHEAP", "MID", "DEAR"}
		if len(got) != len(want) {
			t.Fatalf("got %d listings, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].PartNumber != w {
				t.Errorf("listing %d = %s, want %s", i, got[i].PartNumber, w)
			}
		}
	})

	t.Run("delisted machines are excluded", func(t *testing.T) {
		// Given one machine still listed and one that sold
		s := newStore(t)
		for _, p := range []string{"HERE", "SOLD"} {
			if err := s.RecordSighting(ctx, prod(p, 1000), "k", base); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.MarkAbsent(ctx, []string{"HERE"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}

		got, err := s.ActiveListings(ctx)
		if err != nil {
			t.Fatalf("ActiveListings: %v", err)
		}

		// Then only what is still buyable comes back
		if len(got) != 1 || got[0].PartNumber != "HERE" {
			t.Errorf("got %+v, want only HERE", got)
		}
	})
}

func TestLastScrape(t *testing.T) {
	ctx := context.Background()

	t.Run("reports the newest sighting", func(t *testing.T) {
		// Given two machines seen at different times
		s := newStore(t)
		later := base.Add(10 * time.Minute)
		if err := s.RecordSighting(ctx, prod("OLD", 1000), "k", base); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("NEW", 2000), "k", later); err != nil {
			t.Fatal(err)
		}

		got, ok, err := s.LastScrape(ctx)
		if err != nil {
			t.Fatalf("LastScrape: %v", err)
		}
		// Then the most recent one is the answer: that is when a scrape last
		// actually succeeded, which is what a freshness claim rests on
		if !ok {
			t.Fatal("LastScrape reported no data despite two sightings")
		}
		if !got.Equal(later) {
			t.Errorf("got %v, want %v", got, later)
		}
	})

	t.Run("a store that never scraped says so rather than claiming the epoch", func(t *testing.T) {
		// Given a fresh database
		s := newStore(t)

		_, ok, err := s.LastScrape(ctx)
		if err != nil {
			t.Fatalf("LastScrape: %v", err)
		}
		// Then ok is false — a zero time would render as 1970 and read as
		// "56 years stale" rather than "no data yet"
		if ok {
			t.Error("LastScrape claimed data on an empty store")
		}
	})
}

func TestPreviousPrice(t *testing.T) {
	ctx := context.Background()

	t.Run("reports the last different price and when it changed", func(t *testing.T) {
		// Given a machine that cost 78000, then dropped to 73600 two hours later
		s := newStore(t)
		drop := base.Add(2 * time.Hour)
		if err := s.RecordSighting(ctx, prod("P", 78000), "k", base); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("P", 73600), "k", drop); err != nil {
			t.Fatal(err)
		}

		got, ok, err := s.PreviousPrice(ctx, "P", 73600)
		if err != nil {
			t.Fatalf("PreviousPrice: %v", err)
		}
		if !ok {
			t.Fatal("no previous price found despite a recorded change")
		}
		if got.From != 78000 {
			t.Errorf("From = %v, want 78000", got.From)
		}
		// And the timestamp is when the NEW price first appeared, not when the
		// old one was last seen — otherwise a change made minutes ago reads as
		// having happened whenever the old price started
		if !got.At.Equal(drop) {
			t.Errorf("At = %v, want %v (when the new price first appeared)", got.At, drop)
		}
	})

	t.Run("a price that never moved has no previous", func(t *testing.T) {
		// Given a machine seen twice at the same price, hours apart so the
		// dedup window does not collapse them
		s := newStore(t)
		if err := s.RecordSighting(ctx, prod("P", 50000), "k", base); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("P", 50000), "k", base.Add(3*time.Hour)); err != nil {
			t.Fatal(err)
		}

		_, ok, err := s.PreviousPrice(ctx, "P", 50000)
		if err != nil {
			t.Fatalf("PreviousPrice: %v", err)
		}
		// Then nothing is claimed: an unchanged price must not render as a move
		if ok {
			t.Error("reported a price change for a machine whose price never moved")
		}
	})

	t.Run("only the most recent move is reported", func(t *testing.T) {
		// Given a price that went 90000 -> 80000 -> 70000
		s := newStore(t)
		for i, p := range []float64{90000, 80000, 70000} {
			at := base.Add(time.Duration(i) * 2 * time.Hour)
			if err := s.RecordSighting(ctx, prod("P", p), "k", at); err != nil {
				t.Fatal(err)
			}
		}

		got, ok, err := s.PreviousPrice(ctx, "P", 70000)
		if err != nil {
			t.Fatalf("PreviousPrice: %v", err)
		}
		if !ok {
			t.Fatal("no previous price found")
		}
		// Then it is the immediately preceding price, not the oldest one
		if got.From != 80000 {
			t.Errorf("From = %v, want 80000 (the price just before the current one)", got.From)
		}
	})

	t.Run("a machine with no history at all is not an error", func(t *testing.T) {
		s := newStore(t)
		_, ok, err := s.PreviousPrice(ctx, "NEVER-SEEN", 1000)
		if err != nil {
			t.Fatalf("PreviousPrice on unknown part: %v", err)
		}
		if ok {
			t.Error("claimed a previous price for a part never recorded")
		}
	})
}

func TestFieldValues(t *testing.T) {
	ctx := context.Background()

	t.Run("splits spec keys into per-field distinct values", func(t *testing.T) {
		// Given two machines that differ in chip, screen and memory
		s := newStore(t)
		for _, sighting := range []struct{ part, key string }{
			{"A", "macbookpro|m4pro|14inch|24gb|1tb"},
			{"B", "macbookpro|m4max|16inch|48gb|1tb"},
		} {
			if err := s.RecordSighting(ctx, prod(sighting.part, 1000), sighting.key, base); err != nil {
				t.Fatal(err)
			}
		}

		// When the filterable values are read
		got, err := s.FieldValues(ctx)
		if err != nil {
			t.Fatalf("FieldValues: %v", err)
		}

		// Then each dimension carries its distinct values, sorted, deduped
		for _, want := range []struct {
			field string
			vals  []string
		}{
			{"model", []string{"macbookpro"}},
			{"cpu", []string{"m4max", "m4pro"}},
			{"screen", []string{"14inch", "16inch"}},
			{"mem", []string{"24gb", "48gb"}},
			{"disk", []string{"1tb"}},
		} {
			if !reflect.DeepEqual(got[want.field], want.vals) {
				t.Errorf("%s = %v, want %v", want.field, got[want.field], want.vals)
			}
		}
	})

	t.Run("sizes are ordered by magnitude, not alphabetically", func(t *testing.T) {
		// Given capacities whose alphabetical order is wrong for a human
		// scanning the list — "1tb" sorts before "256gb", "2tb" before "512gb"
		s := newStore(t)
		for i, key := range []string{
			"macbookpro|m4|14inch|16gb|256gb",
			"macbookpro|m4|14inch|24gb|512gb",
			"macbookpro|m4pro|16inch|48gb|1tb",
			"macbookpro|m4max|16inch|128gb|2tb",
		} {
			if err := s.RecordSighting(ctx, prod(string(rune('A'+i)), 1000), key, base); err != nil {
				t.Fatal(err)
			}
		}

		got, err := s.FieldValues(ctx)
		if err != nil {
			t.Fatalf("FieldValues: %v", err)
		}

		// Then each list reads smallest to largest, across unit boundaries
		if want := []string{"256gb", "512gb", "1tb", "2tb"}; !reflect.DeepEqual(got["disk"], want) {
			t.Errorf("disk = %v, want %v", got["disk"], want)
		}
		if want := []string{"16gb", "24gb", "48gb", "128gb"}; !reflect.DeepEqual(got["mem"], want) {
			t.Errorf("mem = %v, want %v", got["mem"], want)
		}
		if want := []string{"14inch", "16inch"}; !reflect.DeepEqual(got["screen"], want) {
			t.Errorf("screen = %v, want %v", got["screen"], want)
		}
		// And values with no size in them stay alphabetical
		if want := []string{"m4", "m4max", "m4pro"}; !reflect.DeepEqual(got["cpu"], want) {
			t.Errorf("cpu = %v, want %v", got["cpu"], want)
		}
	})

	t.Run("empty segments are not values", func(t *testing.T) {
		// Given a Display, which has no chip, memory or disk
		s := newStore(t)
		if err := s.RecordSighting(ctx, prod("D", 1000), "display||27inch||", base); err != nil {
			t.Fatal(err)
		}

		// When the values are read
		got, err := s.FieldValues(ctx)
		if err != nil {
			t.Fatalf("FieldValues: %v", err)
		}

		// Then absent dimensions yield nothing: empty means "unknown", and
		// offering "" as a filter value would be offering a filter that matches
		// only the products nobody knows the spec of
		for _, field := range []string{"cpu", "mem", "disk"} {
			if len(got[field]) != 0 {
				t.Errorf("%s = %v, want no values", field, got[field])
			}
		}
		if !reflect.DeepEqual(got["screen"], []string{"27inch"}) {
			t.Errorf("screen = %v, want [27inch]", got["screen"])
		}
	})

	t.Run("delisted stock is excluded", func(t *testing.T) {
		// Given one machine that is still listed and one that has sold
		s := newStore(t)
		for _, sighting := range []struct{ part, key string }{
			{"A", "macbookpro|m4pro|14inch|24gb|1tb"},
			{"GONE", "imac|m4|24inch|16gb|512gb"},
		} {
			if err := s.RecordSighting(ctx, prod(sighting.part, 1000), sighting.key, base); err != nil {
				t.Fatal(err)
			}
		}
		// When one is delisted
		if err := s.MarkAbsent(ctx, []string{"A"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}

		got, err := s.FieldValues(ctx)
		if err != nil {
			t.Fatalf("FieldValues: %v", err)
		}

		// Then its values are gone: the question is "what can I filter on
		// right now", and sold stock would offer values matching nothing
		if !reflect.DeepEqual(got["model"], []string{"macbookpro"}) {
			t.Errorf("model = %v, want only the still-listed machine", got["model"])
		}
		if len(got["cpu"]) != 1 || got["cpu"][0] != "m4pro" {
			t.Errorf("cpu = %v, want only [m4pro]", got["cpu"])
		}
	})

	t.Run("an empty store yields no values rather than an error", func(t *testing.T) {
		// Given a database that has never scraped
		s := newStore(t)

		// When the values are read
		got, err := s.FieldValues(ctx)
		if err != nil {
			t.Fatalf("FieldValues on empty store: %v", err)
		}

		// Then every field is present but empty, so callers can say "not yet"
		// rather than distinguishing nil from missing
		for _, field := range []string{"model", "cpu", "screen", "mem", "disk"} {
			if len(got[field]) != 0 {
				t.Errorf("%s = %v, want empty", field, got[field])
			}
		}
	})
}

func TestMarkAbsent(t *testing.T) {
	t.Run("increments miss_count only for parts missing from the scrape", func(t *testing.T) {
		// Given two active listings
		s := newStore(t)
		ctx := context.Background()
		for _, p := range []string{"A", "B"} {
			if err := s.RecordSighting(ctx, prod(p, 1000), "k1", base); err != nil {
				t.Fatal(err)
			}
		}

		// When a scrape sees only A
		if err := s.MarkAbsent(ctx, []string{"A"}); err != nil {
			t.Fatal(err)
		}

		// Then only B's miss_count moved
		a, _ := s.Get(ctx, "A")
		b, _ := s.Get(ctx, "B")
		if a.MissCount != 0 {
			t.Errorf("A.MissCount = %d, want 0", a.MissCount)
		}
		if b.MissCount != 1 {
			t.Errorf("B.MissCount = %d, want 1", b.MissCount)
		}
	})

	t.Run("an empty scrape increments every active listing", func(t *testing.T) {
		// Given two active listings
		s := newStore(t)
		ctx := context.Background()
		for _, p := range []string{"A", "B"} {
			if err := s.RecordSighting(ctx, prod(p, 1000), "k1", base); err != nil {
				t.Fatal(err)
			}
		}

		// When nothing at all is present
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}

		// Then both incremented
		for _, p := range []string{"A", "B"} {
			l, _ := s.Get(ctx, p)
			if l.MissCount != 1 {
				t.Errorf("%s.MissCount = %d, want 1", p, l.MissCount)
			}
		}
	})

	t.Run("a present part's stale miss_count is reset even when no rule matches it", func(t *testing.T) {
		// Given a listing that accumulated misses (its rule was deleted, so
		// RecordSighting — the other reset path — never runs for it again)
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}

		// When it reappears on the grid
		if err := s.MarkAbsent(ctx, []string{"A"}); err != nil {
			t.Fatal(err)
		}

		// Then the count restarts from zero — otherwise its eventual real
		// disappearance would delist up to that many cycles early
		l, _ := s.Get(ctx, "A")
		if l.MissCount != 0 {
			t.Errorf("MissCount = %d, want 0 after being seen", l.MissCount)
		}
	})

	t.Run("already delisted rows are left alone", func(t *testing.T) {
		// Given a listing that has already been delisted
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}

		// When another scrape misses it again
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}

		// Then its miss_count did not grow
		l, _ := s.Get(ctx, "A")
		if l.MissCount != 1 {
			t.Errorf("MissCount = %d, want 1 — delisted rows are frozen", l.MissCount)
		}
	})
}

func TestDelist(t *testing.T) {
	t.Run("fires exactly at the threshold not before", func(t *testing.T) {
		// Given a listing missed twice with a threshold of 3
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err := s.MarkAbsent(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}

		// When delist runs at threshold 3
		got, err := s.Delist(ctx, 3, base)
		if err != nil {
			t.Fatal(err)
		}

		// Then nothing is delisted yet
		if len(got) != 0 {
			t.Fatalf("delisted %d rows at miss_count 2, want 0", len(got))
		}

		// And when the third miss lands, it fires
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		got, err = s.Delist(ctx, 3, base)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].PartNumber != "A" {
			t.Fatalf("Delist = %+v, want one row for A", got)
		}
		if got[0].DelistedAt == nil || *got[0].DelistedAt != base.Unix() {
			t.Errorf("DelistedAt = %v, want %d", got[0].DelistedAt, base.Unix())
		}
	})

	t.Run("is idempotent — a second call does not return the same row again", func(t *testing.T) {
		// Given a listing over the threshold that has already been delisted
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		first, err := s.Delist(ctx, 1, base)
		if err != nil {
			t.Fatal(err)
		}
		if len(first) != 1 {
			t.Fatalf("first Delist returned %d rows, want 1", len(first))
		}

		// When Delist runs again
		second, err := s.Delist(ctx, 1, base.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}

		// Then it returns nothing
		if len(second) != 0 {
			t.Errorf("second Delist returned %+v, want none", second)
		}
	})

	t.Run("delisted rows drop out of ActiveCount", func(t *testing.T) {
		// Given two listings, one of which will be delisted
		s := newStore(t)
		ctx := context.Background()
		for _, p := range []string{"A", "B"} {
			if err := s.RecordSighting(ctx, prod(p, 1000), "k1", base); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.MarkAbsent(ctx, []string{"A"}); err != nil {
			t.Fatal(err)
		}

		// When B crosses the threshold
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}

		// Then only A is active
		n, _ := s.ActiveCount(ctx)
		if n != 1 {
			t.Errorf("ActiveCount = %d, want 1", n)
		}
	})

	t.Run("returned rows carry the fields a notification needs", func(t *testing.T) {
		// Given a delisted machine that was flagged as a deal
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1234), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeal(ctx, "A"); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}

		// When it is delisted
		got, err := s.Delist(ctx, 1, base)
		if err != nil {
			t.Fatal(err)
		}

		// Then the caller gets everything it needs to write the message
		if len(got) != 1 {
			t.Fatalf("got %d rows, want 1", len(got))
		}
		l := got[0]
		if l.PartNumber != "A" || l.Price != 1234 || l.SpecKey != "k1" || !l.WasDeal || l.Title == "" || l.URL == "" {
			t.Errorf("Listing = %+v, want fully populated with WasDeal true", l)
		}
	})
}

func TestReappearance(t *testing.T) {
	t.Run("a part seen again resets miss_count and clears delisted_at", func(t *testing.T) {
		// Given a machine that vanished and got delisted
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}

		// When Apple puts it back on the grid
		back := base.Add(48 * time.Hour)
		if err := s.RecordSighting(ctx, prod("A", 950), "k1", back); err != nil {
			t.Fatal(err)
		}

		// Then it is active again with a clean slate
		l, err := s.Get(ctx, "A")
		if err != nil {
			t.Fatal(err)
		}
		if l.MissCount != 0 {
			t.Errorf("MissCount = %d, want 0", l.MissCount)
		}
		if l.DelistedAt != nil {
			t.Errorf("DelistedAt = %v, want nil", *l.DelistedAt)
		}
		if l.Price != 950 || l.LastSeen != back.Unix() {
			t.Errorf("Listing = %+v, want price 950 at %d", l, back.Unix())
		}
		n, _ := s.ActiveCount(ctx)
		if n != 1 {
			t.Errorf("ActiveCount = %d, want 1", n)
		}
	})

	t.Run("a reappearing part can be delisted again later", func(t *testing.T) {
		// Given a machine that was delisted and came back
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 1, base); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base.Add(48*time.Hour)); err != nil {
			t.Fatal(err)
		}

		// When it disappears a second time
		if err := s.MarkAbsent(ctx, nil); err != nil {
			t.Fatal(err)
		}
		got, err := s.Delist(ctx, 1, base.Add(72*time.Hour))
		if err != nil {
			t.Fatal(err)
		}

		// Then it is reported again — this is a genuinely new disappearance
		if len(got) != 1 {
			t.Errorf("Delist returned %d rows, want 1", len(got))
		}
	})
}

func TestMarkDeal(t *testing.T) {
	t.Run("sets was_deal and is safe to call twice", func(t *testing.T) {
		// Given an active listing
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if l, _ := s.Get(ctx, "A"); l.WasDeal {
			t.Fatal("WasDeal should start false")
		}

		// When it is flagged twice
		if err := s.MarkDeal(ctx, "A"); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeal(ctx, "A"); err != nil {
			t.Fatal(err)
		}

		// Then the flag is set
		l, _ := s.Get(ctx, "A")
		if !l.WasDeal {
			t.Error("WasDeal = false, want true")
		}
	})

	t.Run("a later sighting does not clear the deal flag", func(t *testing.T) {
		// Given a flagged listing
		s := newStore(t)
		ctx := context.Background()
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeal(ctx, "A"); err != nil {
			t.Fatal(err)
		}

		// When it is seen again at a boring price
		if err := s.RecordSighting(ctx, prod("A", 1100), "k1", base.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}

		// Then it is still remembered as having been a deal
		l, _ := s.Get(ctx, "A")
		if !l.WasDeal {
			t.Error("WasDeal = false, want true — the flag is sticky for delist notifications")
		}
	})
}

func TestContextCancellation(t *testing.T) {
	t.Run("a cancelled context fails every method", func(t *testing.T) {
		// Given a store and an already-cancelled context
		s := newStore(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// When each method is called
		// Then each returns an error rather than doing work
		if err := s.RecordSighting(ctx, prod("A", 1000), "k1", base); err == nil {
			t.Error("RecordSighting: want error")
		}
		if _, err := s.PriceBand(ctx, "k1", 90, base); err == nil {
			t.Error("PriceBand: want error")
		}
		if err := s.MarkAbsent(ctx, nil); err == nil {
			t.Error("MarkAbsent: want error")
		}
		if _, err := s.Delist(ctx, 1, base); err == nil {
			t.Error("Delist: want error")
		}
		if err := s.MarkDeal(ctx, "A"); err == nil {
			t.Error("MarkDeal: want error")
		}
		if _, err := s.ActiveCount(ctx); err == nil {
			t.Error("ActiveCount: want error")
		}
	})
}

func TestIsolationBetweenStores(t *testing.T) {
	t.Run("two named in-memory stores share no data", func(t *testing.T) {
		// Given two stores opened under different names
		a, err := Open(OpenMemory("isolation-a"))
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		b, err := Open(OpenMemory("isolation-b"))
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		ctx := context.Background()

		// When one is written to
		if err := a.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}

		// Then the other is untouched
		na, _ := a.ActiveCount(ctx)
		nb, _ := b.ActiveCount(ctx)
		if na != 1 {
			t.Errorf("a.ActiveCount = %d, want 1", na)
		}
		if nb != 0 {
			t.Errorf("b.ActiveCount = %d, want 0 — stores must not share a database", nb)
		}
	})

	t.Run("the same name reopened sees the earlier writes while a handle is open", func(t *testing.T) {
		// Given a store with data, kept open so the shared cache survives
		dsn := OpenMemory("isolation-shared")
		a, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		ctx := context.Background()
		if err := a.RecordSighting(ctx, prod("A", 1000), "k1", base); err != nil {
			t.Fatal(err)
		}

		// When a second handle opens the same name
		b, err := Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()

		// Then it sees the same database — this is what cache=shared buys us
		n, _ := b.ActiveCount(ctx)
		if n != 1 {
			t.Errorf("ActiveCount = %d, want 1 — cache=shared must alias the same db", n)
		}
	})
}

func TestConnectionPool(t *testing.T) {
	t.Run("writes through a multi-connection pool are all visible", func(t *testing.T) {
		// Given a store whose pool may hand out several connections
		s := newStore(t)
		pool, err := s.SQL()
		if err != nil {
			t.Fatal(err)
		}
		pool.SetMaxOpenConns(4)
		ctx := context.Background()

		// When 50 distinct parts are written concurrently
		errs := make(chan error, 50)
		for i := 0; i < 50; i++ {
			go func(i int) {
				errs <- s.RecordSighting(ctx, prod(partName(i), float64(1000+i)), "k1", base)
			}(i)
		}
		for i := 0; i < 50; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent RecordSighting: %v", err)
			}
		}

		// Then every write landed in the same database
		n, err := s.ActiveCount(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n != 50 {
			t.Errorf("ActiveCount = %d, want 50 — pooled connections must share one db", n)
		}
		h, _ := s.PriceBand(ctx, "k1", 90, base)
		if h.Samples != 50 {
			t.Errorf("Samples = %d, want 50", h.Samples)
		}
		if h.Low != 1000 {
			t.Errorf("Low = %v, want 1000", h.Low)
		}
	})
}

func partName(i int) string {
	return "P" + string(rune('A'+i/26)) + string(rune('A'+i%26))
}

// TestNoFilesOnDisk is the guard for the hard constraint: the store must never
// create a database file. It snapshots the working directory tree, hammers the
// store, and fails if anything new showed up.
func TestNoFilesOnDisk(t *testing.T) {
	// Given a snapshot of every file under the working directory
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, wd)

	// When the store is exercised heavily — 200+ writes across every method
	s, err := Open(OpenMemory("no-files-on-disk"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for i := 0; i < 220; i++ {
		at := base.Add(time.Duration(i) * 2 * time.Hour)
		if err := s.RecordSighting(ctx, prod(partName(i%60), float64(900+i)), "k1", at); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkAbsent(ctx, []string{partName(i % 60)}); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkDeal(ctx, partName(i%60)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Delist(ctx, 3, at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PriceBand(ctx, "k1", 90, at); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ActiveCount(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Then not one new file exists anywhere under the working directory
	after := snapshot(t, wd)
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("new file appeared on disk: %s — the store must stay in memory", p)
		}
	}
}

func snapshot(t *testing.T, root string) map[string]bool {
	t.Helper()
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			seen[p] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return seen
}

// The before/after snapshot in TestNoFilesOnDisk only catches files a run
// creates. A database left behind by an earlier run — a real occurrence during
// development, when OpenMemory was briefly given a plain filename — survives it
// unnoticed, and then quietly backs the "tests never touch disk" claim with a
// file that is sitting right there. This asserts the absolute condition
// instead: no database file may exist in the package tree at all.
func TestNoDatabaseFileExistsAtAll(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Given the package directory
	// When it is scanned for anything SQLite would have written
	err = filepath.Walk(wd, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".db", ".sqlite", ".sqlite3":
			// Then finding one means a test opened a file-backed database
			t.Errorf("database file on disk: %s — tests must use OpenMemory", path)
		}
		if strings.HasSuffix(path, ".db-wal") || strings.HasSuffix(path, ".db-shm") {
			t.Errorf("sqlite sidecar on disk: %s — tests must use OpenMemory", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
