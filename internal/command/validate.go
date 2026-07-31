package command

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// Caps on everything a message can inflate. These are not stylistic: rules are
// scanned per product on every cron tick, so an unbounded rule set is a
// self-inflicted CPU burn that one chat message could arrange.
const (
	MaxRules    = 100 // total rules in the store
	MaxElements = 20  // elements in mem, disk or keywords
	MaxNameLen  = 64  // characters in a rule name
	MaxValueLen = 32  // characters in one filter value
)

// checkName validates a rule name: non-empty, within the length cap, and free
// of control characters.
func checkName(s string) (string, error) {
	name := strings.TrimSpace(s)
	if name == "" {
		return "", errors.New("rule name is empty: expected a name identifying the rule")
	}
	if err := checkControl("name", name); err != nil {
		return "", err
	}
	// Runes, not bytes: the cap is about how the name reads, and counting bytes
	// would silently make it a third as long for a CJK name.
	if n := len([]rune(name)); n > MaxNameLen {
		return "", fmt.Errorf("rule name is %d characters, the limit is %d", n, MaxNameLen)
	}
	return name, nil
}

// checkControl rejects any control character.
//
// A newline in a rule name forges extra lines in an alert message — the rule
// name is echoed into notifications — and corrupts the layout of every reply
// that lists rules. Escaping cannot fix that: the character is legitimate
// markup-free text, it is the line structure it fakes that is the problem, so it
// is refused at the door instead.
func checkControl(field, s string) error {
	for _, r := range s {
		if unicode.IsControl(r) {
			return fmt.Errorf("%s contains a control character (%q): control characters are not allowed", field, r)
		}
	}
	return nil
}

// checkValue validates one filter value: control-free and within the cap.
func checkValue(field, s string) error {
	if err := checkControl(field, s); err != nil {
		return err
	}
	if n := len([]rune(s)); n > MaxValueLen {
		return fmt.Errorf("%s value %q is %d characters, the limit is %d", field, s, n, MaxValueLen)
	}
	return nil
}

// parseList splits a comma-separated value and validates every element.
func parseList(field, s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("%s has an empty element: expected comma-separated values", field)
		}
		if err := checkValue(field, p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if len(out) > MaxElements {
		return nil, fmt.Errorf("%s has %d elements, the limit is %d", field, len(out), MaxElements)
	}
	return out, nil
}

// parseNumber parses a numeric field and rejects NaN and ±Inf.
//
// config.Validate rejects them too, but rejecting here as well is what lets the
// error name the field the user actually typed. NaN is the dangerous one: every
// comparison against it is false, so a NaN expect passes every range check and
// then makes match.Classify report "normal price" for every price forever — a
// monitor that silently never fires.
func parseNumber(field, s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a number, got %q", field, s)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s must be a real number, got %q", field, s)
	}
	return v, nil
}

// normalizeList normalizes every element of a parsed list value.
func normalizeList(list []string) []string {
	for i, v := range list {
		list[i] = config.NormalizeValue(v)
	}
	return list
}

// applyFields writes the named fields onto r, validating each as it goes. Only
// keys present in kv are touched, which is what makes `set` a partial update.
func applyFields(r *config.Rule, kv map[string]string) error {
	for _, field := range fieldNames {
		v, ok := kv[field]
		if !ok {
			continue
		}
		switch field {
		case "name":
			name, err := checkName(v)
			if err != nil {
				return err
			}
			r.Name = name
		case "model", "screen":
			if err := checkValue(field, v); err != nil {
				return err
			}
			// A comma here is refused rather than stored. These fields match
			// exactly, so "macbookpro,imac" is not "either" — it is one value no
			// product ever has, and the rule would sit there matching nothing
			// while looking deliberate. The error names the fields that do take
			// lists, because wanting "either" is the reasonable thing to want.
			if strings.Contains(v, ",") {
				return fmt.Errorf("%s takes a single value, got %q: only cpu, mem, disk and keywords accept comma-separated lists", field, v)
			}
			// Normalized exactly as the YAML loader normalizes: product values
			// are lowercase and the match is exact, so "MacBookPro" stored
			// verbatim is a rule that silently never fires.
			if field == "model" {
				r.Model = config.NormalizeValue(v)
			} else {
				r.Screen = config.NormalizeValue(v)
			}
		case "cpu", "mem", "disk", "keywords":
			list, err := parseList(field, v)
			if err != nil {
				return err
			}
			switch field {
			case "cpu":
				// Spaces stripped as well as lowercased, matching the parser:
				// the chip "M4 Pro" is stored "m4pro", and a user who types the
				// name as Apple writes it must reach the same value.
				for i, s := range list {
					list[i] = strings.ReplaceAll(config.NormalizeValue(s), " ", "")
				}
				r.CPU = list
			case "mem":
				r.Mem = normalizeList(list)
			case "disk":
				r.Disk = normalizeList(list)
			case "keywords":
				// Deliberately not normalized: keywords match against titles,
				// which are case- and language-sensitive. Same as the YAML path.
				r.Keywords = list
			}
		case "expect", "under", "over":
			n, err := parseNumber(field, v)
			if err != nil {
				return err
			}
			switch field {
			case "expect":
				r.Expect = n
			case "under":
				r.Under = n
			case "over":
				r.Over = n
			}
		}
	}
	return nil
}
