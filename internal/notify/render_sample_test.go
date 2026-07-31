package notify

import (
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// TestRenderSamples prints representative messages so the exact wire format can
// be reviewed by eye. It asserts nothing; run with -v to see the output.
func TestRenderSamples(t *testing.T) {
	p := apple.Product{
		Title:    "Refurbished 14-inch MacBook Pro Apple M4 Pro Chip",
		Mem:      "48gb",
		Disk:     "1tb",
		Price:    19600,
		Currency: "NT$",
		Ship:     "24 小時內",
		URL:      "https://www.apple.com/tw/shop/product/FXYZ2TA/A",
	}

	cases := []struct {
		name string
		v    match.Verdict
	}{
		{"deal + lowest ever", match.Verdict{
			Rule: "mbp-14-48gb", Band: match.BandDeal, DiffPct: -12.5,
			History: match.History{Samples: 7, Low: 19600, IsLowest: true}, Notify: true,
		}},
		{"deal + not lowest", match.Verdict{
			Rule: "mbp-14-48gb", Band: match.BandDeal, DiffPct: -8,
			History: match.History{Samples: 7, Low: 18900, IsLowest: false}, Notify: true,
		}},
		{"normal + no history", match.Verdict{Rule: "any-mbp", Band: match.BandNormal, DiffPct: 2, Notify: true}},
		{"unknown band + no history", match.Verdict{Rule: "watchlist", Band: match.BandUnknown, Notify: true}},
	}

	for _, c := range cases {
		t.Logf("\n--- ListedMessage: %s ---\n%s\n", c.name, chat.TelegramRenderer{}.Listed(p, c.v))
	}
	t.Logf("\n--- DelistedMessage ---\n%s\n", chat.TelegramRenderer{}.Delisted(p.Title, p.Price, p.URL, p.Currency))
	t.Logf("\n--- ParseFailureMessage ---\n%s\n", chat.TelegramRenderer{}.ParseFailure(3))
}
