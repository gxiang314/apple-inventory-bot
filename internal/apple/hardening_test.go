package apple

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// gridHTML wraps tile JSON in the minimal page shape ParseGrid reads.
func gridHTML(tiles string) string {
	return fmt.Sprintf(
		`<html><body><div role="main"><script>window.REFURB_GRID_BOOTSTRAP = {"tiles":[%s]}</script></div></body></html>`,
		tiles)
}

// TestParseGridDropsOffHostProductURLs pins that a productDetailsUrl resolving
// anywhere but the list page's own host yields no URL at all. Concatenated onto
// the base, "@evil.example/x" would parse with evil.example as the real host —
// a URL both fetched by Backfill (carrying the COOKIES value) and rendered as
// the alert's link.
func TestParseGridDropsOffHostProductURLs(t *testing.T) {
	tests := []struct {
		name, rel, want string
	}{
		{"root-relative stays on host", `/tw/shop/product/x`, "https://www.apple.com/tw/shop/product/x"},
		// net/url resolves a leading @ as a relative path segment, so the
		// userinfo trick lands harmlessly on the base host — what matters is
		// that the host is NOT evil.example, as it was under concatenation.
		{"userinfo trick stays on host", `@evil.example/x`, "https://www.apple.com/tw/shop/refurbished/@evil.example/x"},
		{"absolute foreign URL is dropped", `https://evil.example/x`, ""},
		{"protocol-relative foreign URL is dropped", `//evil.example/x`, ""},
		{"same-host cleartext downgrade is dropped", `http://www.apple.com/x`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := gridHTML(fmt.Sprintf(
				`{"partNumber":"P1","title":"t","price":{"currentPrice":{"raw_amount":1}},"productDetailsUrl":%q}`, tt.rel))
			got, err := ParseGrid(strings.NewReader(page), "https://www.apple.com/tw/shop/refurbished/mac")
			if err != nil {
				t.Fatalf("ParseGrid: %v", err)
			}
			if got[0].URL != tt.want {
				t.Errorf("URL = %q, want %q", got[0].URL, tt.want)
			}
		})
	}
}

// TestParseGridCapsTheTitle pins the title cap: an absurdly long title must not
// survive into a Product, where it would push the rendered alert past
// Telegram's message limit and get the whole alert rejected mid-truncation.
func TestParseGridCapsTheTitle(t *testing.T) {
	long := strings.Repeat("很", maxTitleRunes+100)
	page := gridHTML(fmt.Sprintf(
		`{"partNumber":"P1","title":%q,"price":{"currentPrice":{"raw_amount":1}},"productDetailsUrl":"/x"}`, long))
	got, err := ParseGrid(strings.NewReader(page), "https://www.apple.com/tw/shop/refurbished/mac")
	if err != nil {
		t.Fatalf("ParseGrid: %v", err)
	}
	if n := len([]rune(got[0].Title)); n != maxTitleRunes {
		t.Errorf("title is %d runes, want capped at %d", n, maxTitleRunes)
	}
}

// TestBackfillFetchesEachDetailPageOnce pins the memo: the grid omits
// tsMemorySize on the same tiles every cycle, and without the cache Backfill
// re-fetched every such detail page every minute, forever. One fetch per part —
// including for pages that state no RAM at all, which is the permanent state of
// every Display.
func TestBackfillFetchesEachDetailPageOnce(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if strings.Contains(r.URL.Path, "display") {
			fmt.Fprint(w, `<html><body><div class="para-list"><p>27 吋顯示器</p></div></body></html>`)
			return
		}
		fmt.Fprint(w, `<html><body><div class="para-list"><p>48GB 統一記憶體</p></div></body></html>`)
	}))
	defer srv.Close()

	c := NewClient(0, "")
	products := func() []Product {
		return []Product{
			{PartNumber: "MAC1", URL: srv.URL + "/mac1"},
			{PartNumber: "DISP1", URL: srv.URL + "/display1"},
		}
	}

	// Given a first cycle backfills both gaps
	got := c.Backfill(t.Context(), products())
	if got[0].Mem != "48gb" {
		t.Errorf("mac mem = %q, want 48gb", got[0].Mem)
	}
	if got[1].Mem != "" {
		t.Errorf("display mem = %q, want empty (it has none)", got[1].Mem)
	}
	if hits.Load() != 2 {
		t.Fatalf("first cycle: %d fetches, want 2", hits.Load())
	}

	// When later cycles see the same gaps
	got = c.Backfill(t.Context(), products())

	// Then no new fetch happens and the cached answers are reused
	if hits.Load() != 2 {
		t.Errorf("second cycle refetched: %d total fetches, want still 2", hits.Load())
	}
	if got[0].Mem != "48gb" {
		t.Errorf("cached mac mem = %q, want 48gb", got[0].Mem)
	}
}
