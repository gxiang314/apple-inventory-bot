package config

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// NaN and ±Inf defeat range checks rather than failing them: every comparison
// against NaN is false, so a naive `expect < 0` test passes and the rule looks
// valid. Downstream, match.Classify's comparisons are false too, so the rule
// reports "normal price" for every price forever. A monitoring rule that can
// never fire is the worst failure mode here — it looks exactly like "no stock".
func TestValidateRejectsNonRealNumbers(t *testing.T) {
	tests := []struct {
		name string
		rule Rule
	}{
		{"NaN expect", Rule{Name: "r", Expect: math.NaN()}},
		{"positive infinity expect", Rule{Name: "r", Expect: math.Inf(1)}},
		{"negative infinity expect", Rule{Name: "r", Expect: math.Inf(-1)}},
		{"NaN under", Rule{Name: "r", Expect: 1000, Under: math.NaN()}},
		{"NaN over", Rule{Name: "r", Expect: 1000, Over: math.NaN()}},
		{"infinite under", Rule{Name: "r", Expect: 1000, Under: math.Inf(1)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a rule carrying a value that is not a real number
			c := Config{Watch: []Rule{tt.rule}}
			// When it is validated
			err := c.Validate()
			// Then it is rejected rather than silently accepted
			if err == nil {
				t.Fatalf("Validate accepted %s — the rule would never fire and never complain", tt.name)
			}
			t.Logf("rejected: %v", err)
		})
	}
}

// YAML has its own spellings for these values, so the guard has to hold on the
// file path too — not just when a rule is built in Go.
func TestLoadRejectsYAMLNonRealNumbers(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"yaml .nan", "watch:\n  - name: r\n    expect: .nan\n"},
		{"yaml .inf", "watch:\n  - name: r\n    expect: .inf\n"},
		{"yaml -.inf", "watch:\n  - name: r\n    expect: -.inf\n"},
		{"nan in a percentage", "watch:\n  - name: r\n    expect: 1000\n    under: .nan\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a watch.yml written by hand with a non-real number
			p := filepath.Join(t.TempDir(), "watch.yml")
			if err := os.WriteFile(p, []byte(tt.body), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			// When it is loaded
			_, err := Load(p)
			// Then loading fails loudly instead of producing a dead rule
			if err == nil {
				t.Fatalf("Load accepted %s — the rule would never fire and never complain", tt.name)
			}
			t.Logf("rejected: %v", err)
		})
	}
}
