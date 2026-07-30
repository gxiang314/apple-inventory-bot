package apple

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// DefaultTimeout bounds a single request when the caller names no timeout.
// Apple's store occasionally stalls instead of refusing, and a monitor that
// hangs forever stops monitoring, so the client never runs without one.
const DefaultTimeout = 15 * time.Second

// Client fetches Apple's refurbished store. It presents itself as Chrome on
// macOS because the plain Go user agent gets served a different, gridless page.
type Client struct {
	HTTP *http.Client

	// Cookie is sent verbatim as the Cookie header when non-empty. Apple's
	// regional store uses it to pin locale and currency.
	Cookie string

	// memCache remembers FetchMem results per part number, including the empty
	// answer ("this page states no RAM" — Displays, legitimately). A part is one
	// physical machine whose detail page never changes, and without the cache
	// Backfill re-fetched every memory-less tile's page on every cron tick,
	// forever. Only successful fetches are cached, so a transient failure is
	// retried next cycle. In-memory on purpose: a restart refetches once.
	memMu    sync.Mutex
	memCache map[string]string
}

// NewClient builds a Client. A zero or negative timeout falls back to
// DefaultTimeout, so a timeout is always in force.
func NewClient(timeout time.Duration, cookie string) *Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{HTTP: &http.Client{Timeout: timeout}, Cookie: cookie}
}

// newRequest builds a GET carrying the browser-ish headers Apple expects.
func (c *Client) newRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("apple: building request for %s: %w", url, err)
	}
	h := req.Header
	h.Set("Connection", "keep-alive")
	h.Set("Pragma", "no-cache")
	h.Set("Cache-Control", "no-cache")
	h.Set("sec-ch-ua", `"Google Chrome";v="89", "Chromium";v="89", ";Not A Brand";v="99"`)
	h.Set("sec-ch-ua-mobile", "?0")
	h.Set("Upgrade-Insecure-Requests", "1")
	h.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 11_2_1) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/89.0.4389.82 Safari/537.36")
	h.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.9")
	h.Set("Sec-Fetch-Site", "none")
	h.Set("Sec-Fetch-Mode", "navigate")
	h.Set("Sec-Fetch-User", "?1")
	h.Set("Sec-Fetch-Dest", "document")
	h.Set("Accept-Language", "en-US,en;q=0.9,zh-CN;q=0.8,zh;q=0.7,zh-TW;q=0.6")
	if c.Cookie != "" {
		h.Set("Cookie", c.Cookie)
	}
	return req, nil
}

// get performs the request and rejects any non-2xx response. Apple answers a
// blocked or moved request with a 200-shaped error page as readily as a real
// status, so the status is checked before the body is ever parsed.
func (c *Client) get(ctx context.Context, url string) (*http.Response, error) {
	req, err := c.newRequest(ctx, url)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("apple: GET %s: %w", url, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("apple: GET %s: unexpected status %d %s", url, resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return resp, nil
}

// Fetch retrieves the refurbished listing at listURL and parses its grid.
// It returns ErrNoGrid when the page no longer carries a usable grid.
func (c *Client) Fetch(ctx context.Context, listURL string) ([]Product, error) {
	resp, err := c.get(ctx, listURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return ParseGrid(resp.Body, listURL)
}

// memRe pulls the RAM size from a detail-page spec bullet like "48GB 統一記憶體".
// Anchored so it only matches a standalone bullet: without the anchor it also
// matches footnote prose such as "測試時使用配備 48GB 統一記憶體的…".
var memRe = regexp.MustCompile(`^(\d+)GB\s*統一記憶體`)

// FetchMem reads a product detail page and returns its RAM, normalised to the
// grid's lowercase form (e.g. "48gb").
//
// A product with no RAM spec is normal, not an error: Displays genuinely have
// none. That case returns "" with a nil error, so only a transport or status
// failure is reported as an error.
func (c *Client) FetchMem(ctx context.Context, productURL string) (string, error) {
	resp, err := c.get(ctx, productURL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return "", fmt.Errorf("apple: parsing detail page %s: %w", productURL, err)
	}

	var mem string
	doc.Find(".para-list p").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		if m := memRe.FindStringSubmatch(strings.TrimSpace(s.Text())); m != nil {
			mem = m[1] + "gb"
			return false
		}
		return true
	})
	return mem, nil
}

// Backfill fills in Mem for products whose grid tile omitted tsMemorySize, by
// reading each one's detail page.
//
// This is best-effort enrichment of an already-usable result, so a single
// lookup failure is logged and skipped rather than failing the batch: losing
// one RAM value is far cheaper than dropping a whole run of alerts. Cancelling
// ctx stops further lookups and returns what has been filled so far.
//
// ponytail: sequential. The refurb grid is dozens of tiles and only the gaps
// are fetched; parallelise with errgroup only if a run measurably drags.
func (c *Client) Backfill(ctx context.Context, products []Product) []Product {
	for i := range products {
		if products[i].Mem != "" {
			continue
		}
		if mem, ok := c.cachedMem(products[i].PartNumber); ok {
			products[i].Mem = mem
			continue
		}
		if ctx.Err() != nil {
			log.Printf("apple: backfill stopped: %v", ctx.Err())
			return products
		}
		mem, err := c.FetchMem(ctx, products[i].URL)
		if err != nil {
			log.Printf("apple: backfill RAM for %s: %v", products[i].PartNumber, err)
			continue
		}
		c.storeMem(products[i].PartNumber, mem)
		products[i].Mem = mem
	}
	return products
}

func (c *Client) cachedMem(part string) (string, bool) {
	c.memMu.Lock()
	defer c.memMu.Unlock()
	mem, ok := c.memCache[part]
	return mem, ok
}

func (c *Client) storeMem(part, mem string) {
	c.memMu.Lock()
	defer c.memMu.Unlock()
	if c.memCache == nil { // callers may build Client as a literal
		c.memCache = make(map[string]string)
	}
	c.memCache[part] = mem
}
