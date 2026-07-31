// Package chat renders domain events into the text one chat platform expects.
//
// Message building lives here rather than in notify because delivery and
// rendering vary independently: Telegram takes HTML, Slack takes mrkdwn, Line
// takes plain text only. Everything in this package is a pure function: no
// network, no clock, no config.
package chat

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// LiveItem is one machine in the /now listing: what is on the grid, with the
// price move that got it there.
//
// Age is passed to Live as a duration rather than read here, keeping this
// package clock-free — the caller already knows when the scrape happened.
type LiveItem struct {
	Title string
	Price float64
	URL   string
	Mem   string
	Disk  string

	// WasPrice is the previous price and Changed how long ago it moved; both
	// are meaningful only when Moved is true. A machine that has only ever had
	// one price must render as a plain price, never as a move of zero.
	Moved    bool
	WasPrice float64
	Changed  time.Duration
}

// Renderer turns a domain event into the text one platform expects. Telegram
// takes HTML, Slack takes mrkdwn, Line takes plain text only.
type Renderer interface {
	Listed(p apple.Product, v match.Verdict) string
	Delisted(title string, price float64, url, currency string) string
	ParseFailure(consecutive int) string
	Live(l []LiveItem, age time.Duration, scraped bool, currency string) string

	// Escape makes arbitrary text inert in this platform's markup mode. It is
	// part of the interface because only the renderer knows its own mode: a rule
	// name like "<b>x" reaches Telegram as an unbalanced tag, and Telegram
	// answers HTML it cannot parse with a 400 — which breaks the owner's alert
	// delivery, not merely one reply. A platform with no markup mode returns the
	// text unchanged, since an escaped entity would be shown literally there.
	Escape(text string) string
}

// MinHistorySamples is the evidence required before the message will say
// anything about price history at all.
//
// One sample is always the product's own sighting — it is recorded before the
// window is queried — so a first-ever listing would otherwise self-compare and
// announce a "90-day low" backed by nothing. Two is barely better. Refurb spec
// buckets are sparse enough that a confident-sounding claim from two data
// points is worse than silence, so the bot says nothing until it has three.
const MinHistorySamples = 3

// defaultCurrency is the Taiwan store's, since that is the default LIST_URL.
const defaultCurrency = "TWD"

// currencySymbol maps the ISO code Apple puts in the grid JSON to the symbol it
// displays on the page. Apple ships a rendered "NT$19,600" beside the raw
// amount, but only the raw amount survives parsing — it is the only form safe to
// do arithmetic on — so the symbol is reattached at render time. An unmapped
// currency falls back to its ISO code: ugly, but never wrong, which beats
// guessing a symbol that several currencies share.
//
// Currency formatting is a property of the money, not of the platform, so every
// renderer shares this map.
var currencySymbol = map[string]string{
	"TWD": "NT$",
	"USD": "US$",
	"JPY": "¥",
	"CNY": "¥",
	"HKD": "HK$",
	"EUR": "€",
	"GBP": "£",
	"AUD": "A$",
	"CAD": "CA$",
	"SGD": "S$",
	"KRW": "₩",
}

// formatPrice renders an amount with thousands separators, dropping the
// decimals when the value is whole. Refurb prices are whole in every currency
// Apple lists, so "NT$19,600" is the normal case and the decimal branch only
// exists so a fractional value never renders as a bare truncated integer.
//
// currency is the ISO code from Apple's JSON ("TWD"), not a symbol.
func formatPrice(amount float64, currency string) string {
	s := strconv.FormatFloat(amount, 'f', 2, 64)
	intPart, frac, _ := strings.Cut(s, ".")

	neg := strings.HasPrefix(intPart, "-")
	intPart = strings.TrimPrefix(intPart, "-")

	var b strings.Builder
	for i, d := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	out := b.String()
	if frac != "00" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	sym, ok := currencySymbol[currency]
	if !ok {
		sym = currency
	}
	return sym + out
}

// bandLine renders the price-band verdict. BandUnknown means the rule set no
// expected price, so there is no opinion to state and the line is omitted
// entirely. BandOver is silenced upstream and never reaches here, but it is
// handled rather than left to fall through.
//
// No platform markup: the band line is the same on every platform.
func bandLine(v match.Verdict) string {
	switch v.Band {
	case match.BandDeal:
		// DiffPct is signed with negative meaning cheaper, so the magnitude
		// below expectation is its negation.
		return fmt.Sprintf("🔥 DEAL — %s below expected", formatPct(-v.DiffPct))
	case match.BandNormal:
		return "Normal price"
	case match.BandOver:
		return fmt.Sprintf("Above expected by %s", formatPct(v.DiffPct))
	default:
		return ""
	}
}

// formatPct renders a percentage to at most one decimal place: 12.5% and 12%.
// Full precision is wrong here — most real price ratios do not terminate, and
// 'f',-1 would render "10.909090909090908%" in an alert.
func formatPct(p float64) string {
	return strings.TrimSuffix(strconv.FormatFloat(p, 'f', 1, 64), ".0") + "%"
}

// relativeTime renders a duration as a rough age: "just now", "3m ago",
// "2h ago", "4d ago".
//
// Rounded deliberately. The reply says how current the data is, and a figure
// like "94s ago" implies a precision the answer does not have — the scrape it
// describes happened at some point during that cron tick, not at an instant.
func relativeTime(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// moveLine renders a price change as a direction, the old price and when it
// moved: "↓ from NT$78,000 (2h ago)".
//
// An arrow rather than a signed number: the useful fact scanning a list is
// which way it went, and "-4,400" needs a moment's parsing to yield the same
// thing. The old price is shown because "dropped 6%" without a baseline is not
// something a buyer can act on.
func moveLine(item LiveItem, currency string) string {
	if !item.Moved {
		return ""
	}
	arrow := "↓"
	if item.Price > item.WasPrice {
		arrow = "↑"
	}
	return fmt.Sprintf("%s from %s (%s)", arrow, formatPrice(item.WasPrice, currency), relativeTime(item.Changed))
}

// liveHeader is the first line of a /now reply: how many machines match and how
// old the answer is.
//
// The age is stated rather than implied. These rows come from the last scrape,
// so a reply that just listed them would present whatever the database happens
// to hold as the current state of the store — which is only true if a scrape
// has run recently, and silently false if it has not.
func liveHeader(n int, age time.Duration, scraped bool) string {
	if !scraped {
		return "No check has completed yet — nothing to report until the first one runs."
	}
	if n == 0 {
		return fmt.Sprintf("Nothing matches your rules right now (checked %s).", relativeTime(age))
	}
	return fmt.Sprintf("%d match%s right now — checked %s", n, pluralES(n), relativeTime(age))
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}

// historyLine states the price-history verdict, or nothing at all when the
// evidence is too thin to support one.
func historyLine(h match.History, currency string) string {
	if h.Samples < MinHistorySamples {
		return ""
	}
	// The window is the one the store actually queried, carried on History —
	// hardcoding "90-day" here claimed a 90-day low over however many days
	// HISTORY_WINDOW_DAYS was really set to.
	window := fmt.Sprintf("%d-day", h.WindowDays)
	count := fmt.Sprintf("(%d samples)", h.Samples)
	if h.IsLowest {
		return fmt.Sprintf("%s low %s", window, count)
	}
	return fmt.Sprintf("not the lowest — %s low %s %s", window, formatPrice(h.Low, currency), count)
}

// parseFailureText is the failed-scrape warning. "Read", not "parse": the
// counter behind it covers network failures as well as unparsable pages, and
// the message must not send the user hunting for a markup change during a
// plain outage. It carries no markup on any platform, so both renderers
// return it unchanged.
func parseFailureText(consecutive int) string {
	return fmt.Sprintf("⚠️ Could not read Apple's page %d times in a row — the page may have changed, or the network is down.", consecutive)
}
