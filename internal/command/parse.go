// Package command turns a chat message into a validated action against the
// rule store and renders the reply.
//
// Everything here is pure or store-only: no HTTP, no Telegram, no auth. That
// separation is deliberate — every branch in this package is testable without a
// network, and the transport that feeds it is someone else's problem.
package command

import (
	"fmt"
	"strings"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// Kind is which command a message asked for.
type Kind int

const (
	KindList Kind = iota
	KindAdd
	KindRemove
	KindSet
	KindSeed
	KindClear
	KindStatus
	KindHelp
	KindFields
	KindNow
)

// Cmd is one parsed message. Which fields carry meaning depends on Kind: Rule
// for add, Name+Fields for set, Name for rm, Force for seed.
type Cmd struct {
	Kind   Kind
	Rule   config.Rule       // KindAdd
	Name   string            // KindRemove, KindSet
	Fields map[string]string // KindSet: only the fields the user named
	Force  bool              // KindSeed
}

// fieldNames is every key accepted in add/set, in the order help lists them.
// Parsing and the help text read from one list so they cannot drift apart.
var fieldNames = []string{"name", "model", "cpu", "screen", "mem", "disk", "keywords", "expect", "under", "over"}

// multiValued is the set of fields taking a comma-separated list. The rest hold
// one value, and a comma in them is a mistake worth naming (see checkSingle):
// "model=macbookpro,imac" is stored verbatim and then matches nothing at all.
var multiValued = map[string]bool{"cpu": true, "mem": true, "disk": true, "keywords": true}

func knownField(k string) bool {
	for _, f := range fieldNames {
		if f == k {
			return true
		}
	}
	return false
}

// Parse turns one chat message into a command.
//
// A leading bot mention is stripped: Telegram appends "@botname" to commands
// sent in a group, so "/watch@my_bot list" is the same request as "/watch list".
//
// Unknown commands and unknown fields are errors, never silently ignored — a
// typo'd filter that parsed as "no filter" would widen a rule to match
// everything, which is exactly the failure the user would not notice.
func Parse(text string) (Cmd, error) {
	// Before tokenizing, not after: strings.Fields treats \n, \r and \t as
	// separators, so a control character embedded in a value would be eaten as
	// whitespace and the per-field guard would never see it. "name=ai\nr" would
	// silently become the name "ai" plus a stray token. Screening the raw text
	// is the only place that catches it.
	if err := checkControl("message", text); err != nil {
		return Cmd{}, err
	}

	fields := strings.Fields(text)
	if len(fields) == 0 {
		return Cmd{}, fmt.Errorf("empty message: expected a command such as /help")
	}

	head := fields[0]
	if !strings.HasPrefix(head, "/") {
		return Cmd{}, fmt.Errorf("%q is not a command: commands start with / (try /help)", head)
	}
	// Strip the "@botname" Telegram appends in group chats.
	head, _, _ = strings.Cut(head, "@")
	args := fields[1:]

	switch head {
	case "/status":
		return Cmd{Kind: KindStatus}, nil
	case "/help":
		return Cmd{Kind: KindHelp}, nil
	// Top-level rather than a /watch subcommand: /watch is the rule-editing
	// namespace, and this reads inventory without touching a rule.
	case "/now":
		return Cmd{Kind: KindNow}, nil
	case "/watch":
		return parseWatch(args)
	default:
		return Cmd{}, fmt.Errorf("unknown command %q: expected /now, /watch, /status or /help", head)
	}
}

func parseWatch(args []string) (Cmd, error) {
	if len(args) == 0 {
		return Cmd{}, fmt.Errorf("/watch needs a subcommand: expected list, fields, add, rm, set, seed or clear")
	}
	sub, rest := args[0], args[1:]

	switch sub {
	case "list":
		return Cmd{Kind: KindList}, nil
	case "fields":
		return Cmd{Kind: KindFields}, nil
	case "clear":
		return Cmd{Kind: KindClear}, nil
	case "seed":
		return parseSeed(rest)
	case "add":
		return parseAdd(rest)
	case "rm":
		return parseRemove(rest)
	case "set":
		return parseSet(rest)
	default:
		return Cmd{}, fmt.Errorf("unknown subcommand %q: expected list, fields, add, rm, set, seed or clear", sub)
	}
}

func parseSeed(rest []string) (Cmd, error) {
	c := Cmd{Kind: KindSeed}
	for _, a := range rest {
		if a != "--force" {
			return Cmd{}, fmt.Errorf("unknown flag %q for /watch seed: expected --force", a)
		}
		c.Force = true
	}
	return c, nil
}

func parseRemove(rest []string) (Cmd, error) {
	if len(rest) != 1 {
		return Cmd{}, fmt.Errorf("/watch rm needs exactly one rule name: expected /watch rm <name>")
	}
	name, err := checkName(rest[0])
	if err != nil {
		return Cmd{}, err
	}
	return Cmd{Kind: KindRemove, Name: name}, nil
}

func parseAdd(rest []string) (Cmd, error) {
	kv, err := parseFields(rest)
	if err != nil {
		return Cmd{}, err
	}
	raw, ok := kv["name"]
	if !ok {
		return Cmd{}, fmt.Errorf("/watch add needs a name: expected name=<name>")
	}
	name, err := checkName(raw)
	if err != nil {
		return Cmd{}, err
	}

	r := config.Rule{Name: name}
	if err := applyFields(&r, kv); err != nil {
		return Cmd{}, err
	}
	return Cmd{Kind: KindAdd, Rule: r}, nil
}

func parseSet(rest []string) (Cmd, error) {
	if len(rest) == 0 {
		return Cmd{}, fmt.Errorf("/watch set needs a rule name: expected /watch set <name> <field>=<value>")
	}
	// A first token that is itself a field assignment means the user omitted the
	// name ("/watch set expect=1"). Taking it as the name would create a rule
	// called "expect=1" rather than reporting the mistake.
	if k, _, ok := strings.Cut(rest[0], "="); ok && knownField(k) {
		return Cmd{}, fmt.Errorf("/watch set is missing the rule name: name is empty, expected /watch set <name> <field>=<value>")
	}
	name, err := checkName(rest[0])
	if err != nil {
		return Cmd{}, err
	}
	kv, err := parseFields(rest[1:])
	if err != nil {
		return Cmd{}, err
	}
	if len(kv) == 0 {
		return Cmd{}, fmt.Errorf("/watch set needs at least one field: expected <field>=<value>, one of %s",
			strings.Join(fieldNames, ", "))
	}
	// Validate the values now so the error names the field the user typed,
	// rather than surfacing later as a whole-ruleset validation failure.
	if err := applyFields(&config.Rule{}, kv); err != nil {
		return Cmd{}, err
	}
	return Cmd{Kind: KindSet, Name: name, Fields: kv}, nil
}

// parseFields splits "key=value" tokens, on the FIRST equals only so a value may
// itself contain one.
func parseFields(args []string) (map[string]string, error) {
	kv := make(map[string]string, len(args))
	for _, a := range args {
		k, v, ok := strings.Cut(a, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not a field assignment: expected <field>=<value>", a)
		}
		if !knownField(k) {
			return nil, fmt.Errorf("unknown field %q: expected one of %s", k, strings.Join(fieldNames, ", "))
		}
		kv[k] = v
	}
	return kv, nil
}
