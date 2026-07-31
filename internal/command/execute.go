package command

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gxiang314/apple-inventory-bot/internal/chat"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// Refresher runs one scrape cycle on demand. *runner.Runner satisfies it.
//
// It is an interface for the usual reason — tests script it without a network —
// but also because the command layer must not gain the ability to do anything
// else to the runner. Triggering a cycle is the whole capability it needs.
type Refresher interface {
	RunOnce(ctx context.Context) error
}

// Executor runs parsed commands against the rule store.
//
// Seed is the watch.yml rule set, loaded by the caller — this package never
// reads a file.
//
// Refresh, MaxAge and Now exist only for /now. All three are optional: with
// Refresh nil the command still answers from stored data and still states its
// age, it just cannot go and get a fresher one. Leaving them unset therefore
// degrades the reply rather than breaking it.
type Executor struct {
	Store *store.Store
	Seed  []config.Rule

	// Refresh re-scrapes when stored data is older than MaxAge.
	Refresh Refresher

	// MaxAge is how old data may be before /now re-scrapes. The caller derives
	// it from the cron interval, so a bot checking every 30 minutes does not
	// claim that half-hour-old prices are current.
	MaxAge time.Duration

	// Now is the clock, injected so tests are deterministic. Nil means
	// time.Now.
	Now func() time.Time
}

// clock reads Now, falling back to the real one.
func (e *Executor) clock() time.Time {
	if e.Now == nil {
		return time.Now()
	}
	return e.Now()
}

// Execute runs one command and returns the reply as PLAIN text.
//
// The reply carries no markup: the caller renders it for its platform (see
// Reply). A returned error means the command could not be run at all — a
// database failure. Anything the user did wrong is a normal reply, because that
// is the answer they asked for, not a fault of the bot.
func (e *Executor) Execute(ctx context.Context, c Cmd) (string, error) {
	switch c.Kind {
	case KindHelp:
		return helpText, nil
	case KindList:
		return e.list(ctx)
	case KindFields:
		return e.fields(ctx)
	case KindNow:
		return e.live(ctx)
	case KindAdd:
		return e.add(ctx, c.Rule)
	case KindSet:
		return e.set(ctx, c.Name, c.Fields)
	case KindRemove:
		return e.remove(ctx, c.Name)
	case KindSeed:
		return e.seed(ctx, c.Force)
	case KindClear:
		return e.clear(ctx)
	case KindStatus:
		return e.status(ctx)
	default:
		return "", fmt.Errorf("unhandled command kind %d", c.Kind)
	}
}

// validateSet runs the whole resulting rule set through the same validation the
// YAML loader uses, so a rule added by chat can never be one the config loader
// would have refused at startup. Reusing config.Validate is the point: two
// implementations of "is this rule sane" would drift.
func validateSet(rules []config.Rule) error {
	return (&config.Config{Watch: rules}).Validate()
}

func (e *Executor) add(ctx context.Context, r config.Rule) (string, error) {
	rules, err := e.Store.Rules(ctx)
	if err != nil {
		return "", err
	}
	for _, existing := range rules {
		// Case-insensitive, matching how the store compares names: adding
		// "MacBook" over "macbook" would replace it, not create a second rule.
		if strings.EqualFold(existing.Name, r.Name) {
			return fmt.Sprintf("A rule called %q already exists. Use /watch set %s <field>=<value> to change it.",
				existing.Name, existing.Name), nil
		}
	}
	if len(rules) >= MaxRules {
		return fmt.Sprintf("Cannot add %q: there are already %d rules and the limit is %d. Remove one first.",
			r.Name, len(rules), MaxRules), nil
	}

	if err := validateSet(append(rules, r)); err != nil {
		return "Rejected: " + err.Error(), nil
	}
	if err := e.Store.PutRule(ctx, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("Added rule %q.\n%s%s", r.Name, describe(r), warn(e.unmatched(ctx, r))), nil
}

func (e *Executor) set(ctx context.Context, name string, kv map[string]string) (string, error) {
	rules, err := e.Store.Rules(ctx)
	if err != nil {
		return "", err
	}
	idx := -1
	for i, existing := range rules {
		if strings.EqualFold(existing.Name, name) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Sprintf("There is no rule called %q. Use /watch list to see them, or /watch add to create it.", name), nil
	}

	// Renaming is refused, not applied: PutRule upserts by name, so writing the
	// rule back under a new name would leave the old row in place and both
	// copies alerting. rm + add states the intent without that trap.
	if _, ok := kv["name"]; ok {
		return "Rejected: a rule's name cannot be changed with set. Use /watch rm and /watch add instead.", nil
	}

	// Apply onto a copy so a rejected change leaves the stored rule alone.
	updated := rules[idx]
	if err := applyFields(&updated, kv); err != nil {
		return "Rejected: " + err.Error(), nil
	}
	rules[idx] = updated

	if err := validateSet(rules); err != nil {
		return "Rejected: " + err.Error(), nil
	}
	if err := e.Store.PutRule(ctx, updated); err != nil {
		return "", err
	}
	return fmt.Sprintf("Updated rule %q.\n%s%s", updated.Name, describe(updated), warn(e.unmatched(ctx, updated))), nil
}

func (e *Executor) remove(ctx context.Context, name string) (string, error) {
	existed, err := e.Store.DeleteRule(ctx, name)
	if err != nil {
		return "", err
	}
	if !existed {
		return fmt.Sprintf("There is no rule called %q — nothing was removed.", name), nil
	}
	return fmt.Sprintf("Removed rule %q.", name), nil
}

func (e *Executor) list(ctx context.Context) (string, error) {
	rules, err := e.Store.Rules(ctx)
	if err != nil {
		return "", err
	}
	if len(rules) == 0 {
		return "No rules are configured. Use /watch add or /watch seed to create some.", nil
	}
	var b strings.Builder
	// Store.Rules already orders by name, so the listing is stable between calls.
	for _, r := range rules {
		fmt.Fprintf(&b, "%s\n%s\n\n", r.Name, describe(r))
	}
	fmt.Fprintf(&b, "%d rule%s total.", len(rules), plural(len(rules)))
	return b.String(), nil
}

// live answers /now: what is on the grid matching your rules, right now.
//
// Stored rows are only as current as the last scrape, so this refreshes first
// when they are older than MaxAge. That is what makes the answer "now" rather
// than "whatever the database happens to hold" — the distinction matters most
// on a bot whose cron is set to a long interval, where reading stored rows
// silently reports prices from half an hour ago.
//
// A refresh that fails is not fatal: stale data plus an honest age beats an
// error, because the machines listed were really on the grid at that time.
func (e *Executor) live(ctx context.Context) (string, error) {
	scrapedAt, ok, err := e.Store.LastScrape(ctx)
	if err != nil {
		return "", err
	}

	if e.shouldRefresh(scrapedAt, ok) {
		// The runner's own busy flag makes a concurrent cron tick a no-op, so a
		// burst of /now cannot stack scrapes on top of each other.
		if err := e.Refresh.RunOnce(ctx); err == nil {
			scrapedAt, ok, err = e.Store.LastScrape(ctx)
			if err != nil {
				return "", err
			}
		}
	}

	listings, err := e.Store.ActiveListings(ctx)
	if err != nil {
		return "", err
	}

	age := e.clock().Sub(scrapedAt)
	// A clock that moved backwards, or a scrape recorded a moment ahead of it,
	// would otherwise render as a negative age.
	if age < 0 {
		age = 0
	}

	items := make([]chat.LiveItem, 0, len(listings))
	for _, l := range listings {
		// Only mem and disk are pulled out: model, cpu and screen are already
		// spelled out in the title Apple gives these machines.
		mem, disk := specStorage(l.SpecKey)
		it := chat.LiveItem{
			Title: l.Title,
			Price: l.Price,
			URL:   l.URL,
			Mem:   mem,
			Disk:  disk,
		}
		// A missing price history is not worth failing the whole reply over:
		// the listing itself is still the answer to the question asked.
		if prev, moved, err := e.Store.PreviousPrice(ctx, l.PartNumber, l.Price); err == nil && moved {
			it.Moved = true
			it.WasPrice = prev.From
			it.Changed = e.clock().Sub(prev.At)
			if it.Changed < 0 {
				it.Changed = 0
			}
		}
		items = append(items, it)
	}

	// Plain text, never platform markup: Execute's contract is that the caller
	// renders for its own platform, and a pre-escaped reply would be escaped
	// twice on the way out. Currency is left empty — listing rows do not carry
	// one, and the renderer falls back to the default store's, the same way
	// sold notices do.
	return chat.PlainRenderer{}.Live(items, age, ok, ""), nil
}

// shouldRefresh reports whether stored data is too old to answer /now with.
//
// A store that has never scraped is always refreshed when it can be: that is a
// fresh install, where "no data yet" is a worse answer than waiting for one
// cycle.
func (e *Executor) shouldRefresh(scrapedAt time.Time, everScraped bool) bool {
	if e.Refresh == nil || e.MaxAge <= 0 {
		return false
	}
	if !everScraped {
		return true
	}
	return e.clock().Sub(scrapedAt) > e.MaxAge
}

// specStorage pulls mem and disk back out of a spec key
// (model|cpu|screen|mem|disk).
//
// A key of the wrong shape yields empties rather than panicking on an index: it
// predates a migration or was hand-edited, and neither is worth failing a
// read-only command over. Empty renders as "no spec line", which is also what a
// Display legitimately produces.
func specStorage(key string) (mem, disk string) {
	parts := strings.Split(key, "|")
	if len(parts) != 5 {
		return "", ""
	}
	return parts[3], parts[4]
}

// fieldOrder is the order /watch fields lists dimensions: broadest first, so
// the reply reads as a narrowing sequence rather than an alphabetical dump.
var fieldOrder = []string{"model", "cpu", "screen", "mem", "disk"}

// fields answers "what can I actually filter on", from what is in stock right
// now rather than from a list maintained by hand. A hardcoded table is wrong
// the moment Apple ships a chip, which is exactly when someone reads it.
func (e *Executor) fields(ctx context.Context) (string, error) {
	vals, err := e.Store.FieldValues(ctx)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("Values currently in stock:\n\n")
	var any bool
	for _, f := range fieldOrder {
		if len(vals[f]) == 0 {
			continue
		}
		any = true
		mark := " (one only)"
		if multiValued[f] {
			mark = " (comma-separated, any-of)"
		}
		fmt.Fprintf(&b, "%s%s\n  %s\n", f, mark, strings.Join(vals[f], ", "))
	}
	if !any {
		// A fresh install has not scraped yet, which is precisely when someone
		// runs this. Saying so beats printing an empty list that reads as "no
		// filters exist".
		return "Nothing is in stock yet, so there are no values to list.\n" +
			"The bot fills this in after its first check — try again in a minute.", nil
	}
	b.WriteString("\nkeywords is free text matched against the title, and ALL of them must appear.\n")
	b.WriteString("These are what is in stock now, not everything Apple makes — a rule may name a value that is out of stock.")
	return b.String(), nil
}

// unmatched returns the filter values in r that nothing currently in stock
// carries, as "field=value" strings.
//
// This is a warning and never a rejection. Watching for something not yet
// listed is the entire point of the bot, so refusing an unseen value would
// block the main use case. But a value that matches nothing is also exactly
// what a typo looks like — and a typo'd rule fails silently, staying quiet for
// days while looking correctly configured. Saying so at the moment it is typed
// is the only cheap point of contact.
func (e *Executor) unmatched(ctx context.Context, r config.Rule) []string {
	vals, err := e.Store.FieldValues(ctx)
	if err != nil {
		return nil // A warning is not worth failing the command over.
	}
	// Nothing in stock means nothing to compare against; every value would be
	// reported unmatched, which is noise rather than a signal.
	var total int
	for _, f := range fieldOrder {
		total += len(vals[f])
	}
	if total == 0 {
		return nil
	}

	has := func(field, v string) bool {
		for _, known := range vals[field] {
			if known == v {
				return true
			}
		}
		return false
	}

	var out []string
	for _, f := range []struct {
		name string
		vals []string
	}{
		{"model", single(r.Model)}, {"screen", single(r.Screen)},
		{"cpu", r.CPU}, {"mem", r.Mem}, {"disk", r.Disk},
	} {
		for _, v := range f.vals {
			if !has(f.name, v) {
				out = append(out, f.name+"="+v)
			}
		}
	}
	return out
}

func single(v string) []string {
	if v == "" {
		return nil
	}
	return []string{v}
}

// warn renders the trailing advisory for a rule that was accepted but may not
// do what the user meant.
func warn(unmatched []string) string {
	if len(unmatched) == 0 {
		return ""
	}
	return fmt.Sprintf("\n\n⚠ Nothing in stock matches %s. That is fine if you are waiting for it — "+
		"but check /watch fields for a typo.", strings.Join(unmatched, " and "))
}

func (e *Executor) seed(ctx context.Context, force bool) (string, error) {
	if len(e.Seed) == 0 {
		return "There are no seed rules configured, so there is nothing to apply.", nil
	}
	added, err := e.Store.SeedRules(ctx, e.Seed, force)
	if err != nil {
		return "", err
	}
	skipped := len(e.Seed) - added
	if force {
		return fmt.Sprintf("Reseeded from watch.yml: added %d rule%s, replacing everything that was there.",
			added, plural(added)), nil
	}
	return fmt.Sprintf("Seeded from watch.yml: added %d rule%s, skipped %d that already existed.",
		added, plural(added), skipped), nil
}

func (e *Executor) clear(ctx context.Context) (string, error) {
	n, err := e.Store.ClearRules(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Removed %d rule%s. No rules are configured now — use /watch seed to restore the defaults.",
		n, plural(n)), nil
}

func (e *Executor) status(ctx context.Context) (string, error) {
	rules, err := e.Store.RuleCount(ctx)
	if err != nil {
		return "", err
	}
	active, err := e.Store.ActiveCount(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d rule%s configured.\n%d listing%s currently active.",
		rules, plural(rules), active, plural(active)), nil
}

// describe renders one rule's filters and price expectation on a single line
// each, in a fixed order so two listings of the same rule always read alike.
func describe(r config.Rule) string {
	var filters []string
	for _, f := range []struct {
		label string
		value string
	}{{"model", r.Model}, {"screen", r.Screen}} {
		if f.value != "" {
			filters = append(filters, f.label+"="+f.value)
		}
	}
	for _, f := range []struct {
		label string
		value []string
	}{{"cpu", r.CPU}, {"mem", r.Mem}, {"disk", r.Disk}, {"keywords", r.Keywords}} {
		if len(f.value) > 0 {
			filters = append(filters, f.label+"="+strings.Join(f.value, ","))
		}
	}
	filterLine := "  matches: everything (no filters)"
	if len(filters) > 0 {
		filterLine = "  matches: " + strings.Join(filters, " · ")
	}

	priceLine := "  price: no expectation set"
	if r.Expect > 0 {
		priceLine = "  price: expect " + num(r.Expect)
		if r.Under > 0 {
			priceLine += ", deal at " + num(r.Under) + "% below"
		}
		if r.Over > 0 {
			priceLine += ", silent above " + num(r.Over) + "%"
		}
	}
	return filterLine + "\n" + priceLine
}

// num renders a float without a trailing ".000000": prices and percentages are
// whole in every case a user types.
func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// helpText documents every command Parse accepts.
//
// The field table carries a cardinality column because that is the question the
// syntax cannot answer: model and screen hold one value while cpu, mem and disk
// take lists, and "model=macbookpro,imac" is otherwise a reasonable-looking
// guess that stores one nonsense value and silently matches nothing.
const helpText = `Commands:

/now — what matches your rules on the store right now
/watch list — show every rule
/watch fields — values that are in stock right now
/watch add name=<name> [field=value ...] — create a rule
/watch set <name> <field>=<value> [...] — change an existing rule
/watch rm <name> — delete a rule
/watch seed — add any watch.yml rules that are missing
/watch seed --force — replace every rule with watch.yml
/watch clear — delete every rule
/status — rule and listing counts
/help — this message

Fields:

  model     one value    macbookpro, macbookair, imac, display …
  cpu       list, any-of m4, m4pro, m4max, a18pro …
  screen    one value    13inch, 14inch, 16inch, 24inch …
  mem       list, any-of 16gb, 24gb, 32gb, 48gb …
  disk      list, any-of 512gb, 1tb, 2tb …
  keywords  list, ALL    free text matched inside the title
  expect    number       the price you consider fair
  under     number       percent below expect that counts as a deal
  over      number       percent above expect that is silenced

"list, any-of" means mem=24gb,32gb matches either. keywords is the exception:
every keyword must appear. model and screen take exactly one value — a comma
in them is a typo, not an or.

Run /watch fields for the values actually in stock; the ones above are examples
and Apple's lineup changes.

Example:
/watch add name=mbp14 model=macbookpro cpu=m4pro screen=14inch mem=24gb,32gb expect=60000 under=10`
