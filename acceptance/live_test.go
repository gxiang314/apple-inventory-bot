//go:build live

package acceptance

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// The live tier answers one question the offline tier cannot: does the scraper
// still understand the page Apple is serving today?
//
// That makes the distinction between "cannot reach Apple" and "reached Apple
// and could not parse it" the whole design. Unreachable is a skip — a runner
// with no egress, a DNS hiccup or an Apple outage says nothing about this
// commit. Reached-but-unparseable is a failure, and it is precisely the signal
// this tier exists to raise.
//
// Assertions are deliberately loose. Refurb stock turns over hourly, so any
// claim about a specific machine, price or count would flap for reasons that
// have nothing to do with the scraper being correct.

const (
	liveListURL  = "https://www.apple.com/tw/shop/refurbished/mac"
	liveHomeURL  = "https://www.apple.com/tw/"
	liveTimeout  = 30 * time.Second
	liveMinCount = 1
)

// skipIfUnreachable turns a transport-level failure into a skip and lets
// everything else through. Only errors that mean "the request never got a real
// answer from Apple" qualify: DNS, dial, TLS, timeout, and the non-2xx statuses
// the client rejects before it ever parses a body.
//
// A parse failure is deliberately NOT in here. Reaching Apple and failing to
// understand the response is the finding, not an excuse.
func skipIfUnreachable(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}

	var dnsErr *net.DNSError
	var urlErr *url.Error
	switch {
	case errors.As(err, &dnsErr):
		t.Skipf("cannot reach Apple (DNS): %v", err)
	case errors.Is(err, context.DeadlineExceeded):
		t.Skipf("cannot reach Apple (timed out after %v): %v", liveTimeout, err)
	case errors.As(err, &urlErr):
		// A *url.Error wrapping a parse error cannot happen: the client parses
		// only after a 2xx body is in hand, and returns that error unwrapped.
		t.Skipf("cannot reach Apple (transport): %v", err)
	case strings.Contains(err.Error(), "unexpected status"):
		// Apple answered, but with a 4xx/5xx — a block, a redirect loop or an
		// outage. Nothing here is evidence about the parser.
		t.Skipf("Apple returned a non-2xx response: %v", err)
	}
}

func TestLiveAppleStoreIsStillParseable(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()

	client := apple.NewClient(liveTimeout, "")

	t.Run("the refurbished grid Apple serves today still parses", func(t *testing.T) {
		// Given the real refurbished Mac store
		// When it is fetched and parsed with the shipped client
		products, err := client.Fetch(ctx, liveListURL)
		skipIfUnreachable(t, err)

		// Then a parse failure here is the alarm this tier exists to raise
		if errors.Is(err, apple.ErrNoGrid) {
			t.Fatalf("reached Apple but found no refurb grid — the page markup has almost certainly changed: %v", err)
		}
		if err != nil {
			t.Fatalf("reached Apple but could not parse the page: %v", err)
		}

		// And the grid yields products
		if len(products) < liveMinCount {
			t.Fatalf("got %d products, want at least %d — an empty grid means the parser stopped finding tiles", len(products), liveMinCount)
		}
		t.Logf("parsed %d products from the live grid", len(products))

		// And every one of them carries the two fields the bot cannot work
		// without: the identity it dedupes and delists on, and the price the
		// whole alert is about.
		for _, p := range products {
			if strings.TrimSpace(p.PartNumber) == "" {
				t.Errorf("a product parsed with no part number — identity is what dedup and delisting run on: %+v", p)
			}
			if p.Price <= 0 {
				t.Errorf("%s parsed with price %v, want a positive amount", p.PartNumber, p.Price)
			}
		}

		// And at least one carries a model, which is what every watch rule
		// filters on. Not all of them: Apple's dimension fields are patchy by
		// design, and demanding all would flap.
		if !anyProduct(products, func(p apple.Product) bool { return p.Model != "" }) {
			t.Errorf("no product carried a model — every watch rule filters on it, so the bot would match nothing")
		}
	})

	t.Run("live products flow through matching and rendering without breaking", func(t *testing.T) {
		// Given the products Apple is listing right now
		products, err := client.Fetch(ctx, liveListURL)
		skipIfUnreachable(t, err)
		if err != nil {
			t.Fatalf("reached Apple but could not parse the page: %v", err)
		}

		// And a rule permissive enough that something on any real grid matches
		rule := config.Rule{Name: "anything", Expect: 1_000_000, Under: 90, Over: 90}

		// When each product is keyed, assessed and rendered, exactly as a scrape
		// cycle would
		var rendered int
		for _, p := range products {
			if !match.Matches(p, rule) {
				continue
			}
			key := match.SpecKey(p)
			for _, field := range []string{p.Model, p.CPU, p.Screen, p.Mem, p.Disk} {
				if strings.Contains(field, "|") {
					t.Errorf("%s parsed a field containing the bucket separator (%q), which would split its price history: key %q", p.PartNumber, field, key)
				}
			}

			verdict := match.Assess(p, rule, match.History{})
			msg := chat.TelegramRenderer{}.Listed(p, verdict) // must not panic on live data

			// Then the rendered alert always carries the price, which is the
			// entire point of the notification.
			if !strings.Contains(msg, "NT$") && !strings.Contains(msg, p.Currency) {
				t.Errorf("%s rendered without a recognisable price:\n%s", p.PartNumber, msg)
			}
			rendered++
		}

		if rendered == 0 {
			t.Fatalf("a rule with no filters matched none of %d live products — matching is broken", len(products))
		}
		t.Logf("matched and rendered %d live products", rendered)
	})

	t.Run("a page that is not the refurb grid raises ErrNoGrid", func(t *testing.T) {
		// This proves the sentinel behind the parse-failure alert is real
		// against live Apple HTML, not just against fixtures: the alert only
		// works if a genuine non-grid page produces exactly this error.

		// Given Apple's Taiwan home page, which is real HTML but not the grid
		// When it is parsed as though it were the listing
		_, err := client.Fetch(ctx, liveHomeURL)
		skipIfUnreachable(t, err)

		// Then the scraper says so with the sentinel the runner keys its alert on
		if !errors.Is(err, apple.ErrNoGrid) {
			t.Fatalf("got err %v, want ErrNoGrid — the parse-failure alert keys on this sentinel", err)
		}
	})
}

func anyProduct(products []apple.Product, pred func(apple.Product) bool) bool {
	for _, p := range products {
		if pred(p) {
			return true
		}
	}
	return false
}
