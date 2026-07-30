package notify

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// Price formatting moved with the renderers to internal/chat; its table-driven
// test moved with it. What stays here is the delegation contract: the exported
// notify.* builders keep producing the Telegram wire format callers depend on.

// sampleProduct is a representative refurb tile used across builder tests.
func sampleProduct() apple.Product {
	return apple.Product{
		PartNumber: "FXYZ2TA/A",
		Title:      "Refurbished 14-inch MacBook Pro M4 Pro",
		Mem:        "48gb",
		Disk:       "1tb",
		Price:      19600,
		Currency:   "NT$",
		Ship:       "24 小時內",
		URL:        "https://www.apple.com/tw/shop/product/FXYZ2TA/A",
	}
}

func TestListedMessage(t *testing.T) {
	t.Run("includes price, specs, shipping, rule and band", func(t *testing.T) {
		// Given a matched product with a deal-band verdict
		p := sampleProduct()
		v := match.Verdict{
			Rule:    "mbp-14-48gb",
			Band:    match.BandDeal,
			DiffPct: -12.5,
			Notify:  true,
		}

		// When building the listing alert
		got := chat.TelegramRenderer{}.Listed(p, v)

		// Then every field the user asked for is present
		for _, want := range []string{
			"NT$19,600",
			p.Title,
			p.URL,
			"48gb",
			"1tb",
			"24 小時內",
			"mbp-14-48gb",
			"12.5%",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("message missing %q\n--- got ---\n%s", want, got)
			}
		}
	})

	t.Run("title is a link to the product URL", func(t *testing.T) {
		// Given a product
		p := sampleProduct()
		// When building the alert
		got := chat.TelegramRenderer{}.Listed(p, match.Verdict{Rule: "r", Band: match.BandUnknown})
		// Then the title is wrapped in an anchor pointing at the URL
		want := `<a href="` + p.URL + `">` + p.Title + `</a>`
		if !strings.Contains(got, want) {
			t.Errorf("expected linked title %q\n--- got ---\n%s", want, got)
		}
	})

	t.Run("escapes a malicious title so HTML parse mode cannot break", func(t *testing.T) {
		// Given a third-party title containing markup and an ampersand
		p := sampleProduct()
		p.Title = `<b>PWN</b> & "quoted" MacBook`
		p.Mem = "16gb<script>"
		p.URL = "https://example.com/a?x=1&y=2"

		// When building the alert
		got := chat.TelegramRenderer{}.Listed(p, match.Verdict{Rule: "r", Band: match.BandUnknown})

		// Then the raw markup never reaches the output
		if strings.Contains(got, "<b>PWN</b>") {
			t.Errorf("unescaped title markup leaked\n--- got ---\n%s", got)
		}
		if strings.Contains(got, "<script>") {
			t.Errorf("unescaped script tag leaked\n--- got ---\n%s", got)
		}
		if !strings.Contains(got, "&lt;b&gt;PWN&lt;/b&gt;") {
			t.Errorf("expected escaped title\n--- got ---\n%s", got)
		}
		if !strings.Contains(got, "&amp;") {
			t.Errorf("expected escaped ampersand\n--- got ---\n%s", got)
		}
	})

	t.Run("band presentation varies by band", func(t *testing.T) {
		tests := []struct {
			name       string
			verdict    match.Verdict
			wantSubs   []string
			absentSubs []string
		}{
			{
				name:     "deal band shows a positive marker and percent below expectation",
				verdict:  match.Verdict{Rule: "r", Band: match.BandDeal, DiffPct: -12.5},
				wantSubs: []string{"DEAL", "12.5%"},
			},
			{
				name:       "normal band is neutral and claims no discount",
				verdict:    match.Verdict{Rule: "r", Band: match.BandNormal, DiffPct: 2},
				wantSubs:   []string{"Normal"},
				absentSubs: []string{"DEAL"},
			},
			{
				name:       "unknown band prints no band line at all",
				verdict:    match.Verdict{Rule: "r", Band: match.BandUnknown},
				absentSubs: []string{"DEAL", "Normal", "Price:"},
			},
			{
				name:     "over band does not crash even though it is silenced upstream",
				verdict:  match.Verdict{Rule: "r", Band: match.BandOver, DiffPct: 30},
				wantSubs: []string{"NT$19,600"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				// Given a verdict in a particular band
				// When building the alert
				got := chat.TelegramRenderer{}.Listed(sampleProduct(), tt.verdict)
				// Then the band line matches the band's presentation rule
				for _, w := range tt.wantSubs {
					if !strings.Contains(got, w) {
						t.Errorf("expected %q\n--- got ---\n%s", w, got)
					}
				}
				for _, a := range tt.absentSubs {
					if strings.Contains(got, a) {
						t.Errorf("did not expect %q\n--- got ---\n%s", a, got)
					}
				}
			})
		}
	})

	t.Run("history presentation is honest about evidence", func(t *testing.T) {
		tests := []struct {
			name       string
			history    match.History
			wantSubs   []string
			absentSubs []string
		}{
			{
				name:       "zero samples prints nothing about history",
				history:    match.History{Samples: 0},
				absentSubs: []string{"low", "sample", "History"},
			},
			{
				name:     "lowest with samples states the claim and the sample count",
				history:  match.History{Samples: 7, Low: 19600, IsLowest: true, WindowDays: 90},
				wantSubs: []string{"90-day low", "7 samples"},
			},
			{
				name:     "not lowest states the window low and the sample count",
				history:  match.History{Samples: 7, Low: 41000, IsLowest: false, WindowDays: 90},
				wantSubs: []string{"not the lowest", "NT$41,000", "7 samples"},
			},
			{
				// One sample is always the product's own sighting, recorded
				// moments earlier. Claiming a "90-day low" off it would be a
				// verdict on no history at all.
				name:       "a lone sample is not evidence and prints nothing",
				history:    match.History{Samples: 1, Low: 41000, IsLowest: true, WindowDays: 90},
				absentSubs: []string{"low", "sample"},
			},
			{
				name:       "two samples are still too thin to claim anything",
				history:    match.History{Samples: 2, Low: 41000, IsLowest: true, WindowDays: 90},
				absentSubs: []string{"low", "sample"},
			},
			{
				name:     "the third sample is where a claim becomes honest",
				history:  match.History{Samples: 3, Low: 41000, IsLowest: false, WindowDays: 90},
				wantSubs: []string{"not the lowest", "NT$41,000", "3 samples"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				// Given a history verdict with a given amount of evidence
				v := match.Verdict{Rule: "r", Band: match.BandUnknown, History: tt.history}
				// When building the alert
				got := chat.TelegramRenderer{}.Listed(sampleProduct(), v)
				// Then history is only claimed when there is evidence for it
				for _, w := range tt.wantSubs {
					if !strings.Contains(got, w) {
						t.Errorf("expected %q\n--- got ---\n%s", w, got)
					}
				}
				for _, a := range tt.absentSubs {
					if strings.Contains(got, a) {
						t.Errorf("did not expect %q\n--- got ---\n%s", a, got)
					}
				}
			})
		}
	})
}

func TestDelistedMessage(t *testing.T) {
	t.Run("reports the sold product with its price and link", func(t *testing.T) {
		// Given a product that disappeared from the grid
		// When building the delisting notice
		got := chat.TelegramRenderer{}.Delisted("Refurbished 14-inch MacBook Pro", 19600, "https://example.com/p", "TWD")
		// Then it names the item, its price and links it
		for _, want := range []string{"Refurbished 14-inch MacBook Pro", "NT$19,600", "https://example.com/p"} {
			if !strings.Contains(got, want) {
				t.Errorf("message missing %q\n--- got ---\n%s", want, got)
			}
		}
	})

	t.Run("escapes a malicious title", func(t *testing.T) {
		// Given a title carrying markup
		// When building the delisting notice
		got := chat.TelegramRenderer{}.Delisted(`<b>x</b> & y`, 100, "https://example.com/?a=1&b=2", "TWD")
		// Then the markup is escaped
		if strings.Contains(got, "<b>x</b>") {
			t.Errorf("unescaped markup leaked\n--- got ---\n%s", got)
		}
		if !strings.Contains(got, "&amp;") {
			t.Errorf("expected escaped ampersand\n--- got ---\n%s", got)
		}
	})
}

func TestParseFailureMessage(t *testing.T) {
	t.Run("names the consecutive failure count", func(t *testing.T) {
		// Given the scraper failed to parse Apple's page repeatedly
		// When building the parse-failure alert
		got := chat.TelegramRenderer{}.ParseFailure(3)
		// Then the user is told how many times running it failed
		if !strings.Contains(got, "3") {
			t.Errorf("expected the failure count\n--- got ---\n%s", got)
		}
		if got == "" {
			t.Error("expected a non-empty message")
		}
	})
}
