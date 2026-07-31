package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// defaultPath is where the container image expects watch.yml to be mounted.
const defaultPath = "/data/watch.yml"

// DefaultPath returns the watch.yml location, overridable via WATCH_CONFIG.
func DefaultPath() string {
	if p := os.Getenv("WATCH_CONFIG"); p != "" {
		return p
	}
	return defaultPath
}

// Load reads, parses, normalizes and validates a watch.yml.
//
// Unknown fields are rejected: a typo'd filter (`dsik:`) would otherwise be
// dropped silently, leaving the rule matching far more than intended.
func Load(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("config: opening %s: %w", path, err)
	}
	defer f.Close()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)

	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		// A completely empty file decodes as io.EOF. That is a legal config:
		// the database is the source of truth after first seed, and an owner
		// who manages rules entirely by chat has nothing to put here.
		if !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("config: parsing %s: yaml: %w", path, err)
		}
	}

	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	return &cfg, nil
}

// LoadOrEmpty is Load for startup: a watch.yml that does not exist is treated
// exactly like an empty one — seed nothing, the database is the source of
// truth — so a fresh /data volume boots instead of crash-looping. The bool
// reports whether the file was missing so the caller can say so in the log;
// every other failure, including a parse error, is still fatal.
func LoadOrEmpty(path string) (*Config, bool, error) {
	cfg, err := Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, true, nil
	}
	return cfg, false, err
}

// normalize lowercases and trims the fields matched against Apple's own
// lowercase attribute values. Keywords are left alone: they are matched as
// substrings of product titles, which are case- and language-sensitive.
func (c *Config) normalize() {
	for i := range c.Watch {
		r := &c.Watch[i]
		r.Name = strings.TrimSpace(r.Name)
		r.Model = NormalizeValue(r.Model)
		r.Screen = NormalizeValue(r.Screen)
		for j, v := range r.CPU {
			// Spaces stripped as well as lowercased: the parser stores "M4 Pro"
			// as "m4pro", so a rule written cpu: [M4 Pro] must reach the same form.
			r.CPU[j] = strings.ReplaceAll(NormalizeValue(v), " ", "")
		}
		for j, v := range r.Mem {
			r.Mem[j] = NormalizeValue(v)
		}
		for j, v := range r.Disk {
			r.Disk[j] = NormalizeValue(v)
		}
	}
}

// NormalizeValue lowercases and trims one filter value, matching the form
// Apple's own dimension values take after parsing. Exported because the chat
// command layer writes the same fields and must apply the same normalization —
// a rule stored as "MacBookPro" compares exact against "macbookpro" and would
// silently never match.
func NormalizeValue(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// Validate reports the first problem that would make the config useless or
// misleading at runtime. Errors name the offending rule so a human can fix it
// without counting list entries.
func (c *Config) Validate() error {
	// Zero rules is deliberately legal: the database is the source of truth
	// after the first seed, so an empty watch.yml means "seed nothing", not a
	// broken deployment. Refusing to start over it bricked every bot whose
	// owner manages rules purely by chat.
	seen := make(map[string]int, len(c.Watch))
	for i, r := range c.Watch {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			return fmt.Errorf("watch[%d]: name is required (it identifies the rule in notifications)", i)
		}
		key := strings.ToLower(name)
		if prev, dup := seen[key]; dup {
			return fmt.Errorf("watch[%d]: duplicate rule name %q (already used by watch[%d])", i, name, prev)
		}
		seen[key] = i

		// NaN and ±Inf must be rejected explicitly, before the range checks.
		// YAML accepts .nan and .inf, and strconv.ParseFloat accepts "NaN" and
		// "Inf" without error, so either can reach here. Neither is caught by a
		// range test: every comparison against NaN is false, so `Expect < 0` and
		// `Expect == 0` both pass and the rule looks valid. It then poisons
		// match.Classify, whose comparisons are all false too, so the rule
		// reports "normal price" for every price forever — a monitor that
		// silently never fires, which is worse than one that errors.
		for _, f := range []struct {
			field string
			v     float64
		}{{"expect", r.Expect}, {"under", r.Under}, {"over", r.Over}} {
			if math.IsNaN(f.v) || math.IsInf(f.v, 0) {
				return fmt.Errorf("watch[%d] %q: %s must be a real number, got %g", i, name, f.field, f.v)
			}
		}

		if r.Expect < 0 {
			return fmt.Errorf("watch[%d] %q: expect must be >= 0, got %g", i, name, r.Expect)
		}
		if r.Under < 0 || r.Under > 100 {
			return fmt.Errorf("watch[%d] %q: under is a percentage and must be 0..100, got %g", i, name, r.Under)
		}
		if r.Over < 0 || r.Over > 100 {
			return fmt.Errorf("watch[%d] %q: over is a percentage and must be 0..100, got %g", i, name, r.Over)
		}
		if r.Expect == 0 && (r.Under > 0 || r.Over > 0) {
			return fmt.Errorf("watch[%d] %q: under/over are percentages of expect, which is 0 — set expect or drop the band", i, name)
		}
	}
	return nil
}
