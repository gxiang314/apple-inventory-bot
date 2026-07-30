// Package match decides which products a user cares about and how good the
// price is. Everything here is a pure function: no network, no database, no
// clock. That is deliberate — this is where the logic bugs live, so it must be
// the easiest package to test.
package match

// Epsilon absorbs IEEE-754 drift when comparing a price against a percentage
// threshold. Expect*(1-Under/100) is exact for some inputs and off by a few ulp
// for others, so a price sitting exactly on the boundary must not flip verdict
// on rounding alone. Every band comparison in this package uses it; keeping it
// here means the store and notify layers can never disagree about where the
// boundary sits.
//
// It lives in the comparison rather than in a pre-rounded threshold because
// these are currency values: the tolerance belongs to the test, not the money.
const Epsilon = 1e-9

// Band classifies a price against a rule's expected price.
type Band int

const (
	BandUnknown Band = iota // rule set no Expect, so no opinion
	BandDeal                // at or below Expect*(1-Under/100)
	BandNormal              // within the band
	BandOver                // above Expect*(1+Over/100) — silenced, never notified
)

func (b Band) String() string {
	switch b {
	case BandDeal:
		return "deal"
	case BandNormal:
		return "normal"
	case BandOver:
		return "over"
	default:
		return "unknown"
	}
}

// History is the verdict against the product's own past prices for its spec
// bucket. Samples is carried so the message can be honest about how much
// evidence is behind the claim — refurb spec buckets are sparse.
type History struct {
	Samples    int
	Low        float64 // lowest price seen in the window, 0 if Samples == 0
	IsLowest   bool    // this price ties or beats every sample in the window
	WindowDays int     // how many days of history the claim is based on
}

// Beats reports whether price ties or undercuts everything in the window. The
// storage layer cannot answer this — it has no candidate price to compare
// against — so it always returns a History with IsLowest false and leaves the
// question here, next to the data. With no samples there is no claim to make.
func (h History) Beats(price float64) bool {
	return h.Samples > 0 && price <= h.Low+Epsilon
}

// Verdict is the full assessment of one product against one rule.
type Verdict struct {
	Rule    string // Rule.Name that matched
	Band    Band
	DiffPct float64 // signed percent vs Expect; negative means cheaper
	History History
	Notify  bool // false when BandOver — the only band that is silenced
}
