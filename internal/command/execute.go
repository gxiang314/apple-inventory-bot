package command

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/store"
)

// Executor runs parsed commands against the rule store.
//
// Seed is the watch.yml rule set, loaded by the caller — this package never
// reads a file.
type Executor struct {
	Store *store.Store
	Seed  []config.Rule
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
	return fmt.Sprintf("Added rule %q.\n%s", r.Name, describe(r)), nil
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
	return fmt.Sprintf("Updated rule %q.\n%s", updated.Name, describe(updated)), nil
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
	}{{"mem", r.Mem}, {"disk", r.Disk}, {"keywords", r.Keywords}} {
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
const helpText = `Commands:

/watch list — show every rule
/watch add name=<name> [model=..] [screen=..] [mem=a,b] [disk=a,b] [keywords=x,y] [expect=N] [under=N] [over=N]
/watch rm <name> — delete a rule
/watch set <name> <field>=<value> [...] — change fields of an existing rule
/watch seed — add any watch.yml rules that are missing
/watch seed --force — replace every rule with watch.yml
/watch clear — delete every rule
/status — rule and listing counts
/help — this message

expect is the price you consider fair. under and over are percentages of it:
under is how far below expect counts as a deal, over is how far above is
silenced entirely.`
