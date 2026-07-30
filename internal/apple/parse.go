package apple

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/tidwall/gjson"
)

// ErrNoGrid reports that the page carried no refurb grid: either the bootstrap
// script is gone or its tiles array is empty. Callers treat this as "Apple
// changed their page", which is a different alarm from a network or HTTP error,
// so it is a sentinel and must stay checkable with errors.Is.
var ErrNoGrid = errors.New("apple: no refurb grid found in page")

// bootstrapPrefix is the assignment goquery hands us inside the grid <script>.
const bootstrapPrefix = "window.REFURB_GRID_BOOTSTRAP ="

// maxTitleRunes caps a tile's title. A real product name is well under 100
// runes; the cap exists so a pathological title cannot push a rendered alert
// past Telegram's 4096-byte message limit, where the byte-level truncation in
// notify would cut mid-tag and the whole alert would be rejected.
const maxTitleRunes = 300

// ParseGrid reads Apple's refurbished-store listing HTML and returns its tiles.
//
// baseURL is the list URL; its scheme and host turn each tile's root-relative
// productDetailsUrl into an absolute link. Dimension fields are lowercased and
// trimmed so they compare directly against config rules.
func ParseGrid(r io.Reader, baseURL string) ([]Product, error) {
	doc, err := goquery.NewDocumentFromReader(r)
	if err != nil {
		return nil, fmt.Errorf("apple: parsing grid page: %w", err)
	}

	var base *url.URL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		base = u
	}

	var products []Product
	var sawGrid bool
	doc.Find("div[role=main] script").Each(func(_ int, s *goquery.Selection) {
		text := s.Text()
		if !strings.Contains(text, bootstrapPrefix) {
			return
		}
		sawGrid = true
		tiles := gjson.Get(strings.Replace(text, bootstrapPrefix, "", 1), "tiles")
		tiles.ForEach(func(_, tile gjson.Result) bool {
			dims := tile.Get("filters.dimensions")
			products = append(products, Product{
				PartNumber: tile.Get("partNumber").String(),
				Title:      capRunes(tile.Get("title").String(), maxTitleRunes),
				Model:      norm(dims.Get("refurbClearModel")),
				Screen:     norm(dims.Get("dimensionScreensize")),
				Mem:        norm(dims.Get("tsMemorySize")),
				Disk:       norm(dims.Get("dimensionCapacity")),
				Price:      tile.Get("price.currentPrice.raw_amount").Float(),
				Currency:   tile.Get("price.priceCurrency").String(),
				Ship:       tile.Get("omnitureModel.customerCommitString").String(),
				URL:        resolveURL(base, tile.Get("productDetailsUrl").String()),
			})
			return true
		})
	})

	// An empty grid is indistinguishable from a missing one for the caller's
	// purpose: either way there is nothing to monitor and the page shape is
	// suspect, so both raise the same sentinel.
	if !sawGrid || len(products) == 0 {
		return nil, ErrNoGrid
	}
	return products, nil
}

// norm lowercases and trims a dimension so it matches config rules verbatim.
func norm(r gjson.Result) string {
	return strings.ToLower(strings.TrimSpace(r.String()))
}

// resolveURL turns a tile's root-relative productDetailsUrl into an absolute
// link on the list page's own host, or "" when it cannot.
//
// Resolution goes through net/url, not string concatenation: concatenated onto
// "https://host", a value like "@evil.example/x" parses with evil.example as
// the real host and the expected host demoted to userinfo. The resolved URL is
// both fetched by Backfill (carrying the COOKIES value) and rendered into an
// href, so anything that resolves off-host is dropped rather than followed.
func resolveURL(base *url.URL, rel string) string {
	if base == nil || rel == "" {
		return ""
	}
	u, err := base.Parse(rel)
	// Scheme is checked as well as host: an absolute "http://www.apple.com/x"
	// keeps the host but downgrades to cleartext, and Backfill would then send
	// the COOKIES value over plain HTTP.
	if err != nil || u.Host != base.Host || u.Scheme != base.Scheme {
		return ""
	}
	return u.String()
}

// capRunes cuts s to at most max runes, never splitting a character.
func capRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
