package match

import (
	"math"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// mbp is a fully-specified laptop tile: every filter field is populated.
func mbp() apple.Product {
	return apple.Product{
		PartNumber: "MX2H3",
		Title:      "翻新 14 吋 macbook pro m4 pro 晶片",
		Model:      "macbookpro",
		CPU:        "m4pro",
		Screen:     "14inch",
		Mem:        "24gb",
		Disk:       "1tb",
		Price:      45000,
	}
}

func TestMatches(t *testing.T) {
	tests := []struct {
		name    string
		product apple.Product
		rule    config.Rule
		want    bool
	}{
		{
			// Given a rule with no filters at all
			// When matched against any product
			// Then it matches, because empty means "don't constrain"
			name:    "empty rule matches everything",
			product: mbp(),
			rule:    config.Rule{Name: "any"},
			want:    true,
		},
		{
			// Given a rule constraining Model
			// When the product has that exact model
			// Then it matches
			name:    "model matches exactly",
			product: mbp(),
			rule:    config.Rule{Model: "macbookpro"},
			want:    true,
		},
		{
			// Given a rule constraining Model to a different value
			// When matched
			// Then it does not match
			name:    "different model rejects",
			product: mbp(),
			rule:    config.Rule{Model: "macbookair"},
			want:    false,
		},
		{
			// Given a rule constraining Screen
			// When the product screen differs
			// Then it does not match
			name:    "different screen rejects",
			product: mbp(),
			rule:    config.Rule{Screen: "16inch"},
			want:    false,
		},
		{
			// Given a Mem any-of list containing the product's memory
			// When matched
			// Then it matches on the second element
			name:    "mem matches any element of the list",
			product: mbp(),
			rule:    config.Rule{Mem: []string{"36gb", "24gb"}},
			want:    true,
		},
		{
			// Given a Mem any-of list without the product's memory
			// When matched
			// Then it does not match
			name:    "mem absent from list rejects",
			product: mbp(),
			rule:    config.Rule{Mem: []string{"16gb", "36gb"}},
			want:    false,
		},
		{
			// Given a Disk any-of list containing the product's capacity
			// When matched
			// Then it matches
			name:    "disk matches any element of the list",
			product: mbp(),
			rule:    config.Rule{Disk: []string{"512gb", "1tb"}},
			want:    true,
		},
		{
			// Given a product whose Mem is empty (Apple omits tsMemorySize on ~1/3 of tiles)
			// When a rule constrains Mem
			// Then it does NOT match — the caller must backfill Mem before matching
			name: "empty product mem never satisfies a mem-constrained rule",
			product: func() apple.Product {
				p := mbp()
				p.Mem = ""
				return p
			}(),
			rule: config.Rule{Mem: []string{"24gb"}},
			want: false,
		},
		{
			// Given a Display, which has neither Mem nor Disk
			// When a rule constrains neither
			// Then it matches — one rule covers Displays without special-casing
			name: "display with empty mem and disk matches unconstrained rule",
			product: apple.Product{
				Title:  "翻新 studio display",
				Model:  "studiodisplay",
				Screen: "27inch",
				Price:  40000,
			},
			rule: config.Rule{Model: "studiodisplay"},
			want: true,
		},
		{
			// Given a rule with a single keyword present in the title
			// When matched
			// Then it matches
			name:    "single keyword present in title",
			product: mbp(),
			rule:    config.Rule{Keywords: []string{"m4 pro"}},
			want:    true,
		},
		{
			// Given a rule with a single keyword absent from the title
			// When matched
			// Then it does not match
			name:    "single keyword absent from title",
			product: mbp(),
			rule:    config.Rule{Keywords: []string{"m4 max"}},
			want:    false,
		},
		{
			// Given two keywords where only one appears in the title
			// When matched
			// Then it does not match — ALL keywords must appear
			name:    "multi keyword where only one matches rejects",
			product: mbp(),
			rule:    config.Rule{Keywords: []string{"m4 pro", "m4 max"}},
			want:    false,
		},
		{
			// Given two keywords both appearing in the title
			// When matched
			// Then it matches
			name:    "multi keyword where all match",
			product: mbp(),
			rule:    config.Rule{Keywords: []string{"翻新", "m4 pro"}},
			want:    true,
		},
		{
			// Given every filter set consistently with the product
			// When matched
			// Then all filters pass together
			name:    "all filters together match",
			product: mbp(),
			rule:    config.Rule{Model: "macbookpro", Screen: "14inch", Mem: []string{"24gb"}, Disk: []string{"1tb"}, Keywords: []string{"m4 pro"}},
			want:    true,
		},
		{
			// Given every filter set but one mismatching
			// When matched
			// Then the whole rule fails — filters are AND-ed
			name:    "one failing filter fails the whole rule",
			product: mbp(),
			rule:    config.Rule{Model: "macbookpro", Screen: "14inch", Mem: []string{"24gb"}, Disk: []string{"2tb"}},
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Matches(tt.product, tt.rule); got != tt.want {
				t.Errorf("Matches() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name        string
		price       float64
		rule        config.Rule
		wantBand    Band
		wantDiffPct float64
	}{
		{
			// Given a rule with no Expect
			// When classifying any price
			// Then the band is unknown and there is no percentage to report
			name:        "expect zero yields unknown band",
			price:       12345,
			rule:        config.Rule{},
			wantBand:    BandUnknown,
			wantDiffPct: 0,
		},
		{
			// Given Expect 50000 and Under 10 (threshold 45000)
			// When the price sits exactly on the deal threshold
			// Then it is a deal — the boundary is inclusive
			name:        "price exactly at deal threshold is a deal",
			price:       45000,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 5},
			wantBand:    BandDeal,
			wantDiffPct: -10,
		},
		{
			// Given Expect 45000 and Under 10 — a threshold that happens to be
			// exactly representable, so this pins the ordinary boundary
			// When the price sits exactly on it
			// Then it is a deal
			name:        "a price exactly on a clean threshold is a deal",
			price:       40500,
			rule:        config.Rule{Expect: 45000, Under: 10, Over: 5},
			wantBand:    BandDeal,
			wantDiffPct: -10,
		},
		{
			// Given Expect 15000 and Under 7, where 15000*0.93 evaluates to
			// 13949.999999999998 rather than 13950 — the drift runs the wrong
			// way, so without Epsilon a machine priced exactly at the
			// threshold the user set would be denied its deal
			// When the price is exactly 13950
			// Then Epsilon absorbs the drift and the deal stands
			name:        "float drift below a threshold still yields a deal",
			price:       13950,
			rule:        config.Rule{Expect: 15000, Under: 7, Over: 5},
			wantBand:    BandDeal,
			wantDiffPct: -7,
		},
		{
			// Given Expect 50000 and Over 5 (ceiling 52500)
			// When the price sits exactly on the ceiling
			// Then it is normal, not over — the ceiling is inclusive
			name:        "price exactly at over ceiling is not over",
			price:       52500,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 5},
			wantBand:    BandNormal,
			wantDiffPct: 5,
		},
		{
			// Given Expect 50000 and Over 5
			// When the price is above the ceiling
			// Then it is over and will be silenced
			name:        "price above over ceiling is over",
			price:       52501,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 5},
			wantBand:    BandOver,
			wantDiffPct: 5.002,
		},
		{
			// Given a price between the deal threshold and the ceiling
			// When classified
			// Then it is normal
			name:        "price inside the band is normal",
			price:       50000,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 5},
			wantBand:    BandNormal,
			wantDiffPct: 0,
		},
		{
			// Given Under 0
			// When the price is exactly Expect
			// Then only at-or-below Expect counts, so it is a deal
			name:        "under zero makes exactly expect a deal",
			price:       50000,
			rule:        config.Rule{Expect: 50000, Under: 0, Over: 5},
			wantBand:    BandDeal,
			wantDiffPct: 0,
		},
		{
			// Given Under 0
			// When the price is a cent above Expect
			// Then it is no longer a deal
			name:        "under zero makes anything above expect not a deal",
			price:       50001,
			rule:        config.Rule{Expect: 50000, Under: 0, Over: 5},
			wantBand:    BandNormal,
			wantDiffPct: 0.002,
		},
		{
			// Given Over 0
			// When the price is strictly above Expect
			// Then it is silenced
			name:        "over zero silences anything strictly above expect",
			price:       50001,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 0},
			wantBand:    BandOver,
			wantDiffPct: 0.002,
		},
		{
			// Given Over 0
			// When the price is exactly Expect
			// Then it is not silenced — the ceiling is inclusive
			name:        "over zero does not silence exactly expect",
			price:       50000,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 0},
			wantBand:    BandNormal,
			wantDiffPct: 0,
		},
		{
			// Given a price well below the deal threshold
			// When classified
			// Then the reported percentage is negative
			name:        "cheaper price reports a negative percentage",
			price:       40000,
			rule:        config.Rule{Expect: 50000, Under: 10, Over: 5},
			wantBand:    BandDeal,
			wantDiffPct: -20,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotBand, gotPct := Classify(tt.price, tt.rule)
			if gotBand != tt.wantBand {
				t.Errorf("Classify() band = %v, want %v", gotBand, tt.wantBand)
			}
			if math.Abs(gotPct-tt.wantDiffPct) > 1e-6 {
				t.Errorf("Classify() diffPct = %v, want %v", gotPct, tt.wantDiffPct)
			}
		})
	}
}

func TestAssess(t *testing.T) {
	rule := config.Rule{Name: "14吋 MBP", Model: "macbookpro", Expect: 50000, Under: 10, Over: 5}

	t.Run("a deal carries the rule name, history and notify true", func(t *testing.T) {
		// Given a matching rule and a price at the deal threshold
		// When assessed with a history saying this is the lowest seen
		// When/Then the verdict carries everything the notifier needs
		p := mbp()
		p.Price = 45000
		h := History{Samples: 7, Low: 45000, IsLowest: true}

		got := Assess(p, rule, h)

		if got.Rule != "14吋 MBP" {
			t.Errorf("Rule = %q, want %q", got.Rule, "14吋 MBP")
		}
		if got.Band != BandDeal {
			t.Errorf("Band = %v, want %v", got.Band, BandDeal)
		}
		if math.Abs(got.DiffPct-(-10)) > 1e-6 {
			t.Errorf("DiffPct = %v, want -10", got.DiffPct)
		}
		if got.History != h {
			t.Errorf("History = %+v, want %+v", got.History, h)
		}
		if !got.Notify {
			t.Error("Notify = false, want true")
		}
	})

	t.Run("an over-priced product is silenced", func(t *testing.T) {
		// Given a price above the over ceiling
		// When assessed
		// Then Notify is false — BandOver is the only silenced band
		p := mbp()
		p.Price = 60000

		got := Assess(p, rule, History{})

		if got.Band != BandOver {
			t.Errorf("Band = %v, want %v", got.Band, BandOver)
		}
		if got.Notify {
			t.Error("Notify = true, want false")
		}
	})

	t.Run("an unknown band still notifies", func(t *testing.T) {
		// Given a rule with no Expect
		// When assessed
		// Then the band is unknown but it is not silenced
		got := Assess(mbp(), config.Rule{Name: "no price opinion"}, History{})

		if got.Band != BandUnknown {
			t.Errorf("Band = %v, want %v", got.Band, BandUnknown)
		}
		if !got.Notify {
			t.Error("Notify = false, want true")
		}
	})
}

func TestSpecKey(t *testing.T) {
	tests := []struct {
		name    string
		product apple.Product
		want    string
	}{
		{
			// Given a fully-specified laptop
			// When bucketing for price history
			// Then all four spec fields join with a pipe
			name:    "full spec joins all five fields",
			product: mbp(),
			want:    "macbookpro|m4pro|14inch|24gb|1tb",
		},
		{
			// Given a Display with no Mem and no Disk
			// When bucketing
			// Then the empty fields stay as empty segments, keeping the key stable
			name: "display keeps empty segments",
			product: apple.Product{
				Model:  "studiodisplay",
				Screen: "27inch",
			},
			want: "studiodisplay||27inch||",
		},
		{
			// Given spec fields Apple returned in mixed case
			// When bucketing
			// Then the key is lowercased so history buckets never split on casing
			name: "mixed case is lowercased",
			product: apple.Product{
				Model:  "MacBookPro",
				CPU:    "M4Pro",
				Screen: "14Inch",
				Mem:    "24GB",
				Disk:   "1TB",
			},
			want: "macbookpro|m4pro|14inch|24gb|1tb",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SpecKey(tt.product); got != tt.want {
				t.Errorf("SpecKey() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFirstMatch(t *testing.T) {
	air := config.Rule{Name: "air", Model: "macbookair"}
	broad := config.Rule{Name: "any pro", Model: "macbookpro"}
	narrow := config.Rule{Name: "24gb pro", Model: "macbookpro", Mem: []string{"24gb"}}

	t.Run("returns the first matching rule in order", func(t *testing.T) {
		// Given two rules that both match, the broader one listed first
		// When finding the first match
		// Then order decides, not specificity
		got, ok := FirstMatch(mbp(), []config.Rule{air, broad, narrow})

		if !ok {
			t.Fatal("ok = false, want true")
		}
		if got.Name != "any pro" {
			t.Errorf("Rule = %q, want %q", got.Name, "any pro")
		}
	})

	t.Run("skips non-matching rules", func(t *testing.T) {
		// Given a leading rule that does not match
		// When finding the first match
		// Then the later matching rule is returned
		got, ok := FirstMatch(mbp(), []config.Rule{air, narrow})

		if !ok {
			t.Fatal("ok = false, want true")
		}
		if got.Name != "24gb pro" {
			t.Errorf("Rule = %q, want %q", got.Name, "24gb pro")
		}
	})

	t.Run("reports no match when nothing matches", func(t *testing.T) {
		// Given only non-matching rules
		// When finding the first match
		// Then ok is false
		if _, ok := FirstMatch(mbp(), []config.Rule{air}); ok {
			t.Error("ok = true, want false")
		}
	})

	t.Run("reports no match for an empty rule list", func(t *testing.T) {
		// Given no rules at all
		// When finding the first match
		// Then ok is false
		if _, ok := FirstMatch(mbp(), nil); ok {
			t.Error("ok = true, want false")
		}
	})
}
