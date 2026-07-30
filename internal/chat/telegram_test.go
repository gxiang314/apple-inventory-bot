package chat

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// fullProduct is a representative refurb tile with every optional field set.
func fullProduct() apple.Product {
	return apple.Product{
		PartNumber: "FXYZ2TA/A",
		Title:      "Refurbished 14-inch MacBook Pro M4 Pro",
		Mem:        "48gb",
		Disk:       "1tb",
		Price:      19600,
		Currency:   "TWD",
		Ship:       "24 小時內",
		URL:        "https://www.apple.com/tw/shop/product/FXYZ2TA/A",
	}
}

// bareProduct has no memory, disk or shipping — a Display tile.
func bareProduct() apple.Product {
	return apple.Product{
		Title:    "Refurbished Studio Display",
		Price:    44900,
		Currency: "TWD",
		URL:      "https://example.com/d",
	}
}

// evilProduct carries markup, ampersands and quotes in every user-visible field.
func evilProduct() apple.Product {
	return apple.Product{
		Title:    `<b>PWN</b> & "quoted" <script>alert(1)</script>`,
		Mem:      "16gb<script>",
		Disk:     "1tb&2tb",
		Price:    1234.5,
		Currency: "CHF",
		Ship:     `"soon" & <i>later</i>`,
		URL:      "https://example.com/a?x=1&y=2",
	}
}

// TestTelegramRendererMatchesLegacyOutput is the regression fence for this
// extraction. The want strings were captured verbatim from internal/notify
// before any code moved, so any drift in the Telegram wire format fails here.
func TestTelegramRendererListedMatchesLegacyOutput(t *testing.T) {
	tests := []struct {
		name    string
		product apple.Product
		verdict match.Verdict
		want    string
	}{
		{
			name:    "deal at the window low renders price, band, history, specs and rule",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "mbp-14-48gb", Band: match.BandDeal, DiffPct: -12.5, History: match.History{Samples: 7, Low: 19600, IsLowest: true, WindowDays: 90}, Notify: true},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\n🔥 DEAL — 12.5% below expected\n90-day low (7 samples)\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: mbp-14-48gb</i>",
		},
		{
			name:    "deal above the window low names the low and the sample count",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "mbp-14-48gb", Band: match.BandDeal, DiffPct: -8, History: match.History{Samples: 5, Low: 18900, WindowDays: 90}, Notify: true},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\n🔥 DEAL — 8% below expected\nnot the lowest — 90-day low NT$18,900 (5 samples)\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: mbp-14-48gb</i>",
		},
		{
			name:    "normal band with no history claims neither a deal nor a low",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "any-mbp", Band: match.BandNormal, DiffPct: 2, Notify: true},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\nNormal price\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: any-mbp</i>",
		},
		{
			name:    "unknown band on a bare product omits band, history, specs and shipping",
			product: bareProduct(),
			verdict: match.Verdict{Rule: "watchlist", Band: match.BandUnknown, Notify: true},
			want:    "<a href=\"https://example.com/d\">Refurbished Studio Display</a>\n<b>NT$44,900</b>\n<i>rule: watchlist</i>",
		},
		{
			name:    "over band still renders even though it is silenced upstream",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "r", Band: match.BandOver, DiffPct: 30},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\nAbove expected by 30%\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: r</i>",
		},
		{
			name:    "two samples are too thin to support any history claim",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "r", Band: match.BandUnknown, History: match.History{Samples: 2, Low: 100, IsLowest: true, WindowDays: 90}},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: r</i>",
		},
		{
			name:    "the third sample is where the history claim appears",
			product: fullProduct(),
			verdict: match.Verdict{Rule: "r", Band: match.BandUnknown, History: match.History{Samples: 3, Low: 41000, WindowDays: 90}},
			want:    "<a href=\"https://www.apple.com/tw/shop/product/FXYZ2TA/A\">Refurbished 14-inch MacBook Pro M4 Pro</a>\n<b>NT$19,600</b>\nnot the lowest — 90-day low NT$41,000 (3 samples)\nRAM 48gb · SSD 1tb\nShips 24 小時內\n<i>rule: r</i>",
		},
		{
			name:    "every Apple-supplied and user-supplied string is HTML-escaped",
			product: evilProduct(),
			verdict: match.Verdict{Rule: `rule<&">`, Band: match.BandDeal, DiffPct: -33.333, History: match.History{Samples: 4, Low: 1200.75, WindowDays: 90}},
			want:    "<a href=\"https://example.com/a?x=1&amp;y=2\">&lt;b&gt;PWN&lt;/b&gt; &amp; &#34;quoted&#34; &lt;script&gt;alert(1)&lt;/script&gt;</a>\n<b>CHF1,234.50</b>\n🔥 DEAL — 33.3% below expected\nnot the lowest — 90-day low CHF1,200.75 (4 samples)\nRAM 16gb&lt;script&gt; · SSD 1tb&amp;2tb\nShips &#34;soon&#34; &amp; &lt;i&gt;later&lt;/i&gt;\n<i>rule: rule&lt;&amp;&#34;&gt;</i>",
		},
	}

	var r TelegramRenderer
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a product and a verdict
			// When the Telegram renderer renders the listing
			got := r.Listed(tt.product, tt.verdict)
			// Then the output is byte-for-byte what notify produced before the extraction
			if got != tt.want {
				t.Errorf("Listed() mismatch\n--- got ---\n%q\n--- want ---\n%q", got, tt.want)
			}
		})
	}
}

func TestTelegramRendererDelistedMatchesLegacyOutput(t *testing.T) {
	tests := []struct {
		name     string
		title    string
		price    float64
		url      string
		currency string
		want     string
	}{
		{
			name:  "sold notice links the title and states the price",
			title: "Refurbished 14-inch MacBook Pro", price: 19600, url: "https://example.com/p", currency: "TWD",
			want: "SOLD — <a href=\"https://example.com/p\">Refurbished 14-inch MacBook Pro</a>\nNT$19,600 — you missed it",
		},
		{
			name:  "markup in the title is escaped",
			title: `<b>x</b> & "y"`, price: 100.25, url: "https://example.com/?a=1&b=2", currency: "CHF",
			want: "SOLD — <a href=\"https://example.com/?a=1&amp;b=2\">&lt;b&gt;x&lt;/b&gt; &amp; &#34;y&#34;</a>\nCHF100.25 — you missed it",
		},
		{
			name:  "an empty currency falls back to the Taiwan store's",
			title: "Plain", price: 500, url: "https://example.com/p", currency: "",
			want: "SOLD — <a href=\"https://example.com/p\">Plain</a>\nNT$500 — you missed it",
		},
	}

	var r TelegramRenderer
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a delisted product
			// When the Telegram renderer renders the notice
			got := r.Delisted(tt.title, tt.price, tt.url, tt.currency)
			// Then the output matches the pre-extraction wire format exactly
			if got != tt.want {
				t.Errorf("Delisted() mismatch\n--- got ---\n%q\n--- want ---\n%q", got, tt.want)
			}
		})
	}
}

func TestTelegramRendererParseFailureMatchesLegacyOutput(t *testing.T) {
	t.Run("names the consecutive failure count", func(t *testing.T) {
		// Given the scraper failed to parse Apple's page three times running
		// When the Telegram renderer renders the warning
		got := TelegramRenderer{}.ParseFailure(3)
		// Then the output matches the pre-extraction wire format exactly
		want := "⚠️ Could not read Apple's page 3 times in a row — the page may have changed, or the network is down."
		if got != want {
			t.Errorf("ParseFailure() = %q, want %q", got, want)
		}
	})
}

func TestTelegramRendererEscapesMaliciousTitle(t *testing.T) {
	t.Run("a script tag never reaches the output raw", func(t *testing.T) {
		// Given a title carrying a script tag, an ampersand and quotes
		p := evilProduct()
		// When the Telegram renderer renders it
		got := TelegramRenderer{}.Listed(p, match.Verdict{Rule: "r", Band: match.BandUnknown})
		// Then the markup is escaped rather than passed through
		if strings.Contains(got, "<script>") {
			t.Errorf("raw script tag leaked\n--- got ---\n%s", got)
		}
		if !strings.Contains(got, "&lt;script&gt;") {
			t.Errorf("expected an escaped script tag\n--- got ---\n%s", got)
		}
		if !strings.Contains(got, "&amp;") {
			t.Errorf("expected an escaped ampersand\n--- got ---\n%s", got)
		}
	})
}

// TestRendererInterfaceIsSatisfied pins that both implementations really are
// interchangeable behind the seam.
func TestRendererInterfaceIsSatisfied(t *testing.T) {
	t.Run("both renderers implement Renderer", func(t *testing.T) {
		// Given the two shipped renderers
		// When they are used through the interface
		var rs = []Renderer{TelegramRenderer{}, PlainRenderer{}}
		// Then every one of them renders a non-empty listing
		for _, r := range rs {
			if r.Listed(fullProduct(), match.Verdict{Rule: "r"}) == "" {
				t.Errorf("%T rendered an empty listing", r)
			}
		}
	})
}
