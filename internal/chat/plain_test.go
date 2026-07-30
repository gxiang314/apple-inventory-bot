package chat

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// TestPlainRendererAddsNoMarkupOfItsOwn pins that a clean product renders with
// zero angle brackets and zero HTML entities — the property Line needs.
func TestPlainRendererAddsNoMarkupOfItsOwn(t *testing.T) {
	tests := []struct {
		name string
		got  func() string
	}{
		{
			name: "a listing with every optional field populated",
			got: func() string {
				return PlainRenderer{}.Listed(fullProduct(), match.Verdict{
					Rule: "mbp-14-48gb", Band: match.BandDeal, DiffPct: -12.5,
					History: match.History{Samples: 7, Low: 19600, IsLowest: true},
				})
			},
		},
		{
			name: "a delisting notice",
			got: func() string {
				return PlainRenderer{}.Delisted("Refurbished 14-inch MacBook Pro", 19600, "https://example.com/p", "TWD")
			},
		},
		{
			name: "a parse-failure warning",
			got:  func() string { return PlainRenderer{}.ParseFailure(3) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given ordinary content with no markup of its own
			// When the plain renderer renders it
			got := tt.got()
			// Then not a single angle bracket appears — the renderer wraps nothing
			if strings.ContainsAny(got, "<>") {
				t.Errorf("plain output contains angle brackets\n--- got ---\n%s", got)
			}
		})
	}
}

// TestPlainRendererLeavesMaliciousInputLiteral pins the other half: markup that
// arrives in the input passes through untouched and unescaped. On Line an
// escaped "&amp;" would be shown to the user verbatim, so escaping is wrong
// here — and harmless, because Line renders no tags.
func TestPlainRendererLeavesMaliciousInputLiteral(t *testing.T) {
	tests := []struct {
		name string
		got  func() string
	}{
		{
			name: "a listing whose every field carries markup",
			got: func() string {
				return PlainRenderer{}.Listed(evilProduct(), match.Verdict{
					Rule: `rule<&">`, Band: match.BandDeal, DiffPct: -33.333,
					History: match.History{Samples: 4, Low: 1200.75},
				})
			},
		},
		{
			name: "a delisting notice whose title carries markup",
			got: func() string {
				return PlainRenderer{}.Delisted(`<b>x</b> & "y"`, 100.25, "https://example.com/?a=1&b=2", "CHF")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given content containing <b>, <script>, & and quotes
			// When the plain renderer renders it
			got := tt.got()
			// Then nothing is escaped into an HTML entity
			for _, entity := range []string{"&lt;", "&gt;", "&amp;", "&#34;", "&#39;", "&quot;"} {
				if strings.Contains(got, entity) {
					t.Errorf("plain output contains the HTML entity %q\n--- got ---\n%s", entity, got)
				}
			}
			// And the caller's original characters survive literally
			if !strings.Contains(got, `& "`) {
				t.Errorf("expected a literal ampersand and quote\n--- got ---\n%s", got)
			}
			// And the renderer contributed no anchor of its own
			if strings.Contains(got, "<a ") || strings.Contains(got, "</a>") {
				t.Errorf("plain output contains a renderer-added anchor\n--- got ---\n%s", got)
			}
		})
	}
}

func TestPlainRendererPutsURLOnItsOwnLine(t *testing.T) {
	t.Run("the product URL is a standalone line", func(t *testing.T) {
		// Given a product with a URL
		p := fullProduct()
		// When the plain renderer renders the listing
		got := PlainRenderer{}.Listed(p, match.Verdict{Rule: "r"})
		// Then the URL occupies a line by itself, so a Line client can linkify it
		found := false
		for _, line := range strings.Split(got, "\n") {
			if line == p.URL {
				found = true
			}
		}
		if !found {
			t.Errorf("expected %q on its own line\n--- got ---\n%s", p.URL, got)
		}
	})
}

// TestBothRenderersAgreeOnPriceFormatting pins that currency formatting is a
// domain concern, not a platform one.
func TestBothRenderersAgreeOnPriceFormatting(t *testing.T) {
	tests := []struct {
		name     string
		amount   float64
		currency string
		want     string
	}{
		{"five-digit TWD price gets one separator", 19600, "TWD", "NT$19,600"},
		{"seven-digit price gets two separators", 1234567, "TWD", "NT$1,234,567"},
		{"non-whole value keeps two decimals", 1234.5, "TWD", "NT$1,234.50"},
		{"mapped USD renders its symbol", 19600, "USD", "US$19,600"},
		{"unmapped currency falls back to its ISO code", 19600, "CHF", "CHF19,600"},
		{"zero renders without separators", 0, "TWD", "NT$0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given an amount and a currency
			p := apple.Product{Title: "t", URL: "https://example.com/x", Price: tt.amount, Currency: tt.currency}
			v := match.Verdict{Rule: "r"}
			// When both renderers render the same listing
			tg := TelegramRenderer{}.Listed(p, v)
			pl := PlainRenderer{}.Listed(p, v)
			// Then both carry the identical formatted price
			if !strings.Contains(tg, tt.want) {
				t.Errorf("telegram output missing %q\n--- got ---\n%s", tt.want, tg)
			}
			if !strings.Contains(pl, tt.want) {
				t.Errorf("plain output missing %q\n--- got ---\n%s", tt.want, pl)
			}
		})
	}
}

// TestBothRenderersShareBandAndHistoryRules pins that the honesty rules about
// evidence live in the domain, so a new platform cannot quietly drop them.
func TestBothRenderersShareBandAndHistoryRules(t *testing.T) {
	tests := []struct {
		name    string
		verdict match.Verdict
		want    []string
		absent  []string
	}{
		{
			name:    "a deal renders its percentage below expectation",
			verdict: match.Verdict{Rule: "r", Band: match.BandDeal, DiffPct: -12.5},
			want:    []string{"DEAL", "12.5%"},
		},
		{
			name:    "an unknown band omits the band line entirely",
			verdict: match.Verdict{Rule: "r", Band: match.BandUnknown},
			absent:  []string{"DEAL", "Normal", "Above expected"},
		},
		{
			name:    "zero samples make no history claim",
			verdict: match.Verdict{Rule: "r", Band: match.BandNormal, History: match.History{Samples: 0}},
			absent:  []string{"low", "sample"},
		},
		{
			name:    "one sample is the product's own sighting and claims nothing",
			verdict: match.Verdict{Rule: "r", Band: match.BandNormal, History: match.History{Samples: 1, Low: 41000, IsLowest: true}},
			absent:  []string{"low", "sample"},
		},
		{
			name:    "two samples are still too thin to claim anything",
			verdict: match.Verdict{Rule: "r", Band: match.BandNormal, History: match.History{Samples: 2, Low: 41000, IsLowest: true}},
			absent:  []string{"low", "sample"},
		},
		{
			name:    "the third sample makes the claim honest",
			verdict: match.Verdict{Rule: "r", Band: match.BandNormal, History: match.History{Samples: 3, Low: 41000}},
			want:    []string{"not the lowest", "NT$41,000", "3 samples"},
		},
	}

	renderers := map[string]Renderer{"telegram": TelegramRenderer{}, "plain": PlainRenderer{}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for platform, r := range renderers {
				// Given a verdict with a particular band and amount of evidence
				// When each renderer renders it
				got := r.Listed(fullProduct(), tt.verdict)
				// Then both agree on what may and may not be claimed
				for _, w := range tt.want {
					if !strings.Contains(got, w) {
						t.Errorf("%s: expected %q\n--- got ---\n%s", platform, w, got)
					}
				}
				for _, a := range tt.absent {
					if strings.Contains(got, a) {
						t.Errorf("%s: did not expect %q\n--- got ---\n%s", platform, a, got)
					}
				}
			}
		})
	}
}

func TestPlainRendererParseFailure(t *testing.T) {
	t.Run("names the consecutive failure count without markup", func(t *testing.T) {
		// Given three consecutive parse failures
		// When the plain renderer renders the warning
		got := PlainRenderer{}.ParseFailure(3)
		// Then the count is present and no markup is
		if !strings.Contains(got, "3") {
			t.Errorf("expected the failure count\n--- got ---\n%s", got)
		}
		if strings.ContainsAny(got, "<>") {
			t.Errorf("plain output contains angle brackets\n--- got ---\n%s", got)
		}
	})
}
