package runner

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// MaxVanishRatio is a ceiling, not a trigger: "more than this fraction" means
// a vanish exactly at the ratio is still allowed through. Four machines with
// two gone is exactly 0.5, and at the default that must delist normally —
// otherwise a user setting 0.5 silently gets 0.49, and half a small watch list
// selling out would go unreported forever.
func TestVanishExactlyAtTheRatioStillDelists(t *testing.T) {
	all := []apple.Product{
		product("V1", 44000), product("V2", 44000),
		product("V3", 44000), product("V4", 44000),
	}
	half := all[:2] // V3 and V4 vanish: exactly 2 of 4

	f := &fakeFetcher{calls: []fetchResult{
		{products: all}, {products: half}, {products: half}, {products: half},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Given four watched machines are tracked
	runOnce(t, r, clock)

	// When exactly half of them vanish, for the full miss threshold
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	runOnce(t, r, clock)

	// Then the guard does not fire — 0.5 is not "more than 0.5"
	if !strings.Contains(n.joined(), "SOLD") {
		t.Errorf("a vanish exactly at MaxVanishRatio was refused; the ratio is a ceiling, not a trigger:\n%s", n.joined())
	}
}

// GUARD 2 must compare tracked-and-now-missing against tracked. If it instead
// subtracts "everything on the grid" from "everything tracked", a grid carrying
// lots of unwatched machines makes `missing` negative or nonsensical and the
// guard stops protecting anything.
func TestVanishRatioCountsTrackedPartsNotGridSize(t *testing.T) {
	watched := func(part string, price float64) apple.Product { return product(part, price) }
	// Unwatched machines: right model, wrong memory, so no rule matches them.
	unwatched := func(part string) apple.Product {
		p := product(part, 30000)
		p.Mem = "8gb"
		return p
	}

	// Three watched machines get tracked — at least minVanishGuardActive, so
	// the ratio guard is in force.
	first := []apple.Product{watched("W1", 44000), watched("W2", 44000), watched("W3", 44000)}

	// Then ALL watched machines vanish at once (100% of tracked), while the
	// grid fills with unwatched machines so the raw count barely moves.
	after := []apple.Product{
		unwatched("U1"), unwatched("U2"), unwatched("U3"), unwatched("U4"),
	}

	f := &fakeFetcher{calls: []fetchResult{
		{products: first}, {products: after}, {products: after}, {products: after},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Given three watched machines were seen and recorded
	runOnce(t, r, clock)

	// When every watched machine disappears at once, with unwatched stock present
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	runOnce(t, r, clock)

	// Then guard 2 should have refused to delist: 100% of tracked stock
	// vanishing in one tick is a scrape problem, not a sellout.
	if strings.Contains(n.joined(), "SOLD") {
		t.Errorf("guard 2 did not fire: 100%% of tracked machines vanished at once but were delisted:\n%s", n.joined())
	}
}

// Below minVanishGuardActive the ratio guard must stand down: a user tracking
// exactly one machine sees a 100% "vanish" the moment it sells, and with the
// guard in force that sale would never be reported and the listing never
// delisted — the guard wedges permanently, since returning early also stops
// the miss counting that would resolve it. Consecutive misses (guard 3) is
// what protects tiny sets from a single bad scrape.
func TestSingleTrackedMachineStillDelistsWhenSold(t *testing.T) {
	only := []apple.Product{product("S1", 44000)}

	f := &fakeFetcher{calls: []fetchResult{
		{products: only}, {err: apple.ErrNoGrid}, {err: apple.ErrNoGrid}, {err: apple.ErrNoGrid},
	}}
	n := &fakeNotifier{}
	r, _, clock := newRunner(t, f, n, []config.Rule{watchRule()})

	// Given exactly one watched machine is tracked, at a deal price
	runOnce(t, r, clock)

	// When it disappears — but only via failed scrapes, which touch nothing
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	if strings.Contains(n.joined(), "SOLD") {
		t.Fatalf("failed scrapes must not delist anything:\n%s", n.joined())
	}

	// When it is genuinely absent from successful scrapes past the threshold.
	// The unwatched machine keeps the grid non-empty (an empty grid is guard 1).
	unwatched := product("U1", 30000)
	unwatched.Mem = "8gb" // wrong memory, so no rule matches it
	f.calls = append(f.calls,
		fetchResult{products: []apple.Product{unwatched}},
		fetchResult{products: []apple.Product{unwatched}},
		fetchResult{products: []apple.Product{unwatched}},
	)
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	runOnce(t, r, clock)

	// Then the sale is reported: 1-of-1 vanishing is a sellout, not a guard case
	if !strings.Contains(n.joined(), "SOLD") {
		t.Errorf("a single tracked machine that sold was never delisted; the vanish guard wedged:\n%s", n.joined())
	}
}
