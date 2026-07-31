package match

import (
	"strings"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// Matches reports whether a product satisfies every filter a rule sets. Unset
// filters (empty string, nil or empty slice) impose no constraint, so a rule
// that names only Model covers a Display as happily as a laptop.
//
// One asymmetry worth knowing: a rule that constrains Mem never matches a
// product whose Mem is empty. Apple omits tsMemorySize on roughly a third of
// grid tiles, so an empty Mem means "unknown", not "no memory" — and a rule
// asking for 24gb must not fire on a machine whose memory nobody knows. The
// caller backfills Mem (from the title, or the product page) before matching.
// The same holds for Disk, which is genuinely absent on Displays.
func Matches(p apple.Product, r config.Rule) bool {
	if r.Model != "" && p.Model != r.Model {
		return false
	}
	if r.Screen != "" && p.Screen != r.Screen {
		return false
	}
	if !anyOf(p.CPU, r.CPU) || !anyOf(p.Mem, r.Mem) || !anyOf(p.Disk, r.Disk) {
		return false
	}
	for _, kw := range r.Keywords {
		if !strings.Contains(p.Title, kw) {
			return false
		}
	}
	return true
}

// anyOf reports whether value equals any allowed element. An empty list is no
// constraint; a non-empty list is never satisfied by an empty (unknown) value.
func anyOf(value string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}

// Classify places a price in a band relative to the rule's Expect and returns
// the signed percentage difference (negative means cheaper than Expect).
//
// Both boundaries are inclusive: a price exactly on the deal threshold is a
// deal, and a price exactly on the over ceiling is not yet over. Epsilon
// absorbs the float drift that would otherwise flip those exact-boundary cases.
//
// Under == 0 collapses the deal threshold onto Expect, so only at-or-below
// Expect is a deal. Over == 0 collapses the ceiling onto Expect, so anything
// strictly above Expect is silenced.
func Classify(price float64, r config.Rule) (Band, float64) {
	if r.Expect == 0 {
		return BandUnknown, 0
	}
	pct := (price - r.Expect) / r.Expect * 100
	switch {
	case price <= r.Expect*(1-r.Under/100)+Epsilon:
		return BandDeal, pct
	case price > r.Expect*(1+r.Over/100)+Epsilon:
		return BandOver, pct
	default:
		return BandNormal, pct
	}
}

// Assess is the full verdict for one product against one rule, with the price
// history for its spec bucket folded in. BandOver is the only silenced band.
func Assess(p apple.Product, r config.Rule, h History) Verdict {
	band, pct := Classify(p.Price, r)
	return Verdict{
		Rule:    r.Name,
		Band:    band,
		DiffPct: pct,
		History: h,
		Notify:  band != BandOver,
	}
}

// SpecKey is the price-history bucket for a product: model|cpu|screen|mem|disk,
// lowercased. Empty fields stay as empty segments so a Display's key
// ("display|||") keeps the same five-segment shape as a laptop's and can
// never collide with a differently-shaped spec. The key deliberately excludes
// year and colour: those vary across otherwise identical machines and would
// shatter already-sparse refurb buckets.
//
// CPU sits second because it is part of what makes a price comparable: an M4
// and an M4 Pro of the same size and memory are different machines at different
// prices, and bucketing them together would report a band spanning both.
// Migration 0004 widened existing four-segment keys to this shape.
func SpecKey(p apple.Product) string {
	return strings.ToLower(strings.Join([]string{p.Model, p.CPU, p.Screen, p.Mem, p.Disk}, "|"))
}

// FirstMatch returns the first rule the product satisfies, in list order.
// Order is the user's priority: the first rule that matches wins, so a broad
// rule listed above a narrow one shadows it.
func FirstMatch(p apple.Product, rules []config.Rule) (config.Rule, bool) {
	for _, r := range rules {
		if Matches(p, r) {
			return r, true
		}
	}
	return config.Rule{}, false
}
