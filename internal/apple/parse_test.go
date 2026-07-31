package apple

import (
	"os"
	"strings"
	"testing"
)

// fixture opens the real trimmed capture of Apple TW's refurb grid.
func fixture(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open("../../testdata/refurb_grid.html")
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestParseGridRealFixture(t *testing.T) {
	// Given the real refurb grid capture
	got, err := ParseGrid(fixture(t), "https://www.apple.com/tw/shop/refurbished/mac")
	if err != nil {
		t.Fatalf("ParseGrid returned error: %v", err)
	}

	t.Run("every tile in the grid becomes a product", func(t *testing.T) {
		// When parsed / Then all 10 tiles survive
		if len(got) != 10 {
			t.Fatalf("got %d products, want 10", len(got))
		}
	})

	t.Run("part numbers are extracted in grid order", func(t *testing.T) {
		// Given the verified part numbers from the capture
		want := []string{
			"FHFA4TA/A", "FHFF4TA/A", "FHFH4TA/A", "FHFE4TA/A", "FHFC4TA/A",
			"FHFG4TA/A", "FHFJ4TA/A", "FWUG3TA/A", "FFF14TA/A", "FX2T3TA/A",
		}
		// When parsed / Then order and values match exactly
		for i, w := range want {
			if got[i].PartNumber != w {
				t.Errorf("product %d: got PartNumber %q, want %q", i, got[i].PartNumber, w)
			}
		}
	})

	t.Run("prices come from the raw amount not the formatted string", func(t *testing.T) {
		// Given the verified prices from the capture
		want := []float64{19600, 19600, 19600, 22000, 22000, 22000, 22000, 42200, 53290, 73600}
		// When parsed / Then each price is the numeric raw_amount
		for i, w := range want {
			if got[i].Price != w {
				t.Errorf("product %d (%s): got Price %v, want %v", i, got[i].PartNumber, got[i].Price, w)
			}
		}
	})

	t.Run("tiles missing tsMemorySize are kept with empty Mem", func(t *testing.T) {
		// Given 8 of 10 tiles in the capture carry no tsMemorySize
		// When parsed / Then they are kept, not dropped, with Mem empty
		var missing int
		for _, p := range got {
			if p.Mem == "" {
				missing++
			}
		}
		if missing != 8 {
			t.Errorf("got %d products with empty Mem, want 8", missing)
		}
	})

	t.Run("a Display has neither capacity nor memory", func(t *testing.T) {
		// Given FFF14TA/A is a Studio Display
		p := byPart(t, got, "FFF14TA/A")
		// When parsed / Then both Disk and Mem are empty
		if p.Disk != "" {
			t.Errorf("got Disk %q, want empty", p.Disk)
		}
		if p.Mem != "" {
			t.Errorf("got Mem %q, want empty", p.Mem)
		}
		if p.Model != "display" {
			t.Errorf("got Model %q, want %q", p.Model, "display")
		}
	})

	t.Run("the chip is derived from the localized title", func(t *testing.T) {
		// Given titles naming the chip as "Apple <chip> 晶片"
		// When parsed / Then each product carries the normalised chip
		for _, c := range []struct{ part, want string }{
			{"FX2T3TA/A", "m4pro"},  // 16 吋 MacBook Pro Apple M4 Pro 晶片
			{"FWUG3TA/A", "m4"},     // 24 吋 iMac Apple M4 晶片
			{"FHFA4TA/A", "a18pro"}, // MacBook Neo Apple A18 Pro 晶片
			{"FFF14TA/A", ""},       // Studio Display has no chip at all
		} {
			if p := byPart(t, got, c.part); p.CPU != c.want {
				t.Errorf("%s: got CPU %q, want %q", c.part, p.CPU, c.want)
			}
		}
	})

	t.Run("chip extraction survives Apple's non-breaking spaces", func(t *testing.T) {
		// Given Apple joins title tokens with U+00A0, which renders identically
		// to a normal space — a pattern written with ASCII spaces silently
		// matches nothing, leaving every CPU empty.
		if !strings.Contains(byPart(t, got, "FX2T3TA/A").Title, " ") {
			t.Fatal("fixture no longer contains U+00A0; this guard is moot")
		}
		// When parsed / Then the chip is still found
		if p := byPart(t, got, "FX2T3TA/A"); p.CPU == "" {
			t.Error("CPU is empty: the NBSP normalisation in parseCPU was lost")
		}
	})

	t.Run("all four models in the capture are represented", func(t *testing.T) {
		// Given the capture spans macbookneo, imac, display and macbookpro
		seen := map[string]bool{}
		for _, p := range got {
			seen[p.Model] = true
		}
		// When parsed / Then each model appears
		for _, m := range []string{"macbookneo", "imac", "display", "macbookpro"} {
			if !seen[m] {
				t.Errorf("model %q missing from parsed products", m)
			}
		}
	})

	t.Run("dimensions are normalised to lowercase for config matching", func(t *testing.T) {
		// Given FX2T3TA/A is a 16-inch MacBook Pro with 24gb RAM
		p := byPart(t, got, "FX2T3TA/A")
		// When parsed / Then every dimension is lowercase and trimmed
		for _, f := range []struct{ name, val, want string }{
			{"Model", p.Model, "macbookpro"},
			{"Screen", p.Screen, "16inch"},
			{"Mem", p.Mem, "24gb"},
			{"Disk", p.Disk, "512gb"},
		} {
			if f.val != f.want {
				t.Errorf("got %s %q, want %q", f.name, f.val, f.want)
			}
		}
	})

	t.Run("scalar fields carry through from the tile", func(t *testing.T) {
		// Given the first tile of the capture
		p := got[0]
		// When parsed / Then title, currency and ship are populated
		// Apple's titles carry U+00A0 non-breaking spaces; keep them verbatim
		// rather than normalising, so the notification renders what Apple shows.
		if p.Title != "MacBook\u00a0Neo Apple\u00a0A18\u00a0Pro 晶片\u00a0- 銀色 (整修品)" {
			t.Errorf("got Title %q", p.Title)
		}
		if p.Currency != "TWD" {
			t.Errorf("got Currency %q, want TWD", p.Currency)
		}
		if p.Ship != "24 小時內" {
			t.Errorf("got Ship %q", p.Ship)
		}
	})

	t.Run("relative productDetailsUrl becomes absolute using the base URL", func(t *testing.T) {
		// Given tiles carry a root-relative path
		// When parsed with a list URL / Then the URL gains that scheme and host
		p := got[0]
		if !strings.HasPrefix(p.URL, "https://www.apple.com/tw/shop/product/fhfa4ta/a/") {
			t.Errorf("got URL %q, want absolute apple.com product URL", p.URL)
		}
	})
}

func byPart(t *testing.T, ps []Product, part string) Product {
	t.Helper()
	for _, p := range ps {
		if p.PartNumber == part {
			return p
		}
	}
	t.Fatalf("part %q not found among %d products", part, len(ps))
	return Product{}
}
