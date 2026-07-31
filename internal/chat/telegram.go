package chat

import (
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// TelegramRenderer renders for Telegram's parse_mode=HTML. Every string that
// originates with Apple or the user is HTML-escaped before it lands in the
// output, because a title containing markup would otherwise break the whole
// message.
type TelegramRenderer struct{}

var _ Renderer = TelegramRenderer{}

// Listed renders the alert for a newly listed product. Price leads, because
// spotting the price without opening the link is the whole point.
func (TelegramRenderer) Listed(p apple.Product, v match.Verdict) string {
	var b strings.Builder

	fmt.Fprintf(&b, "<a href=\"%s\">%s</a>\n", html.EscapeString(p.URL), html.EscapeString(p.Title))
	fmt.Fprintf(&b, "<b>%s</b>\n", html.EscapeString(formatPrice(p.Price, p.Currency)))

	if line := bandLine(v); line != "" {
		b.WriteString(line + "\n")
	}
	if line := historyLine(v.History, p.Currency); line != "" {
		b.WriteString(line + "\n")
	}

	// Specs on one line — Telegram messages get long once several products match.
	specs := []string{}
	if p.Mem != "" {
		specs = append(specs, "RAM "+html.EscapeString(p.Mem))
	}
	if p.Disk != "" {
		specs = append(specs, "SSD "+html.EscapeString(p.Disk))
	}
	if len(specs) > 0 {
		b.WriteString(strings.Join(specs, " · ") + "\n")
	}
	if p.Ship != "" {
		fmt.Fprintf(&b, "Ships %s\n", html.EscapeString(p.Ship))
	}
	fmt.Fprintf(&b, "<i>rule: %s</i>", html.EscapeString(v.Rule))

	return b.String()
}

// Delisted renders the notice for a product that left the grid. Refurb stock is
// one-of-a-kind, so a delisting means it sold — the user missed it.
//
// currency is the ISO code, same as everywhere else; an empty one falls back to
// the Taiwan store's, since that is the default LIST_URL.
func (TelegramRenderer) Delisted(title string, price float64, url, currency string) string {
	if currency == "" {
		currency = defaultCurrency
	}
	return fmt.Sprintf("SOLD — <a href=\"%s\">%s</a>\n%s — you missed it",
		html.EscapeString(url),
		html.EscapeString(title),
		html.EscapeString(formatPrice(price, currency)),
	)
}

// ParseFailure warns that Apple's page could not be parsed N times in a row,
// which almost always means the scraper broke rather than the store being empty.
func (TelegramRenderer) ParseFailure(consecutive int) string {
	return parseFailureText(consecutive)
}

// Live renders the current matching stock as a linked list, price first.
//
// Every field is escaped: the titles come from Apple and a stray "&" or "<" in
// one of them would make Telegram reject the whole message with a 400, losing
// the entire reply rather than mangling one line.
func (TelegramRenderer) Live(items []LiveItem, age time.Duration, scraped bool, currency string) string {
	if currency == "" {
		currency = defaultCurrency
	}
	var b strings.Builder
	b.WriteString(html.EscapeString(liveHeader(len(items), age, scraped)))
	for _, it := range items {
		fmt.Fprintf(&b, "\n\n<a href=\"%s\">%s</a>\n", html.EscapeString(it.URL), html.EscapeString(it.Title))
		fmt.Fprintf(&b, "<b>%s</b>", html.EscapeString(formatPrice(it.Price, currency)))
		if line := moveLine(it, currency); line != "" {
			fmt.Fprintf(&b, "  %s", html.EscapeString(line))
		}
		if specs := specLine(it); specs != "" {
			fmt.Fprintf(&b, "\n%s", html.EscapeString(specs))
		}
	}
	return b.String()
}

// Escape neutralises markup for parse_mode=HTML.
func (TelegramRenderer) Escape(text string) string { return html.EscapeString(text) }
