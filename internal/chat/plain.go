package chat

import (
	"fmt"
	"strings"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// PlainRenderer renders with no markup at all: no tags, no escaping, URLs on
// their own line so a client that linkifies bare URLs can find them. This is
// what Line takes — it has no rich-text mode, so an escaped entity would show
// up literally as "&amp;" in front of the user.
type PlainRenderer struct{}

var _ Renderer = PlainRenderer{}

// Listed renders the alert for a newly listed product. Same information and
// same order as the Telegram renderer; only the markup differs.
func (PlainRenderer) Listed(p apple.Product, v match.Verdict) string {
	var b strings.Builder

	b.WriteString(p.Title + "\n")
	b.WriteString(formatPrice(p.Price, p.Currency) + "\n")

	if line := bandLine(v); line != "" {
		b.WriteString(line + "\n")
	}
	if line := historyLine(v.History, p.Currency); line != "" {
		b.WriteString(line + "\n")
	}

	specs := []string{}
	if p.Mem != "" {
		specs = append(specs, "RAM "+p.Mem)
	}
	if p.Disk != "" {
		specs = append(specs, "SSD "+p.Disk)
	}
	if len(specs) > 0 {
		b.WriteString(strings.Join(specs, " · ") + "\n")
	}
	if p.Ship != "" {
		b.WriteString("Ships " + p.Ship + "\n")
	}
	b.WriteString("rule: " + v.Rule + "\n")
	b.WriteString(p.URL)

	return b.String()
}

// Delisted renders the notice for a product that left the grid, with the URL on
// its own trailing line.
func (PlainRenderer) Delisted(title string, price float64, url, currency string) string {
	if currency == "" {
		currency = defaultCurrency
	}
	return fmt.Sprintf("SOLD — %s\n%s — you missed it\n%s", title, formatPrice(price, currency), url)
}

// ParseFailure warns that Apple's page could not be parsed N times in a row.
func (PlainRenderer) ParseFailure(consecutive int) string {
	return parseFailureText(consecutive)
}

// Live renders the current matching stock, newest price move included.
func (PlainRenderer) Live(items []LiveItem, age time.Duration, scraped bool, currency string) string {
	if currency == "" {
		currency = defaultCurrency
	}
	var b strings.Builder
	b.WriteString(liveHeader(len(items), age, scraped))
	for _, it := range items {
		b.WriteString("\n\n" + it.Title + "\n")
		b.WriteString(formatPrice(it.Price, currency))
		if line := moveLine(it, currency); line != "" {
			b.WriteString("  " + line)
		}
		b.WriteString("\n")
		if specs := specLine(it); specs != "" {
			b.WriteString(specs + "\n")
		}
		b.WriteString(it.URL)
	}
	return b.String()
}

// specLine renders the memory and disk a listing carries, or nothing when it
// carries neither — a Display has no memory to report.
func specLine(it LiveItem) string {
	var specs []string
	if it.Mem != "" {
		specs = append(specs, "RAM "+it.Mem)
	}
	if it.Disk != "" {
		specs = append(specs, "SSD "+it.Disk)
	}
	return strings.Join(specs, " · ")
}

// Escape is the identity: a plain-text platform has no markup mode, so an
// escaped entity would be displayed literally as "&amp;" rather than "&".
func (PlainRenderer) Escape(text string) string { return text }
