package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTempYAML drops a fixture watch.yml into the test's temp dir and returns
// its path. Test inputs only — nothing outside t.TempDir() is ever touched.
func writeTempYAML(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "watch.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	return path
}

func TestLoadHappyPath(t *testing.T) {
	// Given a watch.yml with one fully populated rule
	path := writeTempYAML(t, `
watch:
  - name: "MacBook Pro 14 deal"
    model: "MacBook Pro"
    screen: "14 inch"
    mem: ["16GB", "32GB"]
    disk: ["512GB"]
    keywords: ["M4", "Pro"]
    expect: 12000
    under: 10
    over: 5
`)

	// When it is loaded
	cfg, err := Load(path)

	// Then it parses without error and every field round-trips
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(cfg.Watch) != 1 {
		t.Fatalf("want 1 rule, got %d", len(cfg.Watch))
	}
	r := cfg.Watch[0]
	if r.Name != "MacBook Pro 14 deal" {
		t.Errorf("name: want %q, got %q", "MacBook Pro 14 deal", r.Name)
	}
	if r.Expect != 12000 || r.Under != 10 || r.Over != 5 {
		t.Errorf("price band: got expect=%v under=%v over=%v", r.Expect, r.Under, r.Over)
	}
	if len(r.Disk) != 1 || r.Disk[0] != "512gb" {
		t.Errorf("disk: want [512gb], got %v", r.Disk)
	}
}

func TestLoadNormalizesFilterFields(t *testing.T) {
	// Given a config whose filter fields carry mixed case and stray whitespace
	path := writeTempYAML(t, `
watch:
  - name: "Normalization"
    model: "  MacBook AIR  "
    screen: " 13 INCH "
    mem: ["  16GB ", "32Gb"]
    disk: ["512GB", " 1TB"]
    keywords: ["  M4 Pro ", "顶配"]
    expect: 9000
`)

	// When it is loaded
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	r := cfg.Watch[0]

	// Then model/screen/mem/disk are lowercased and trimmed,
	// and keywords keep their original case and spacing.
	if r.Model != "macbook air" {
		t.Errorf("model: want %q, got %q", "macbook air", r.Model)
	}
	if r.Screen != "13 inch" {
		t.Errorf("screen: want %q, got %q", "13 inch", r.Screen)
	}
	if len(r.Mem) != 2 || r.Mem[0] != "16gb" || r.Mem[1] != "32gb" {
		t.Errorf("mem: want [16gb 32gb], got %v", r.Mem)
	}
	if len(r.Disk) != 2 || r.Disk[0] != "512gb" || r.Disk[1] != "1tb" {
		t.Errorf("disk: want [512gb 1tb], got %v", r.Disk)
	}
	if len(r.Keywords) != 2 || r.Keywords[0] != "  M4 Pro " || r.Keywords[1] != "顶配" {
		t.Errorf("keywords must be untouched, got %#v", r.Keywords)
	}
}

func TestLoadRejectsBadConfigs(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string // substring the error must mention
	}{
		{
			// Given a rule with no name, Then it is rejected because the name
			// is what identifies the rule in a notification.
			name: "rule without a name is rejected",
			yaml: `
watch:
  - model: "MacBook Pro"
    expect: 10000
`,
			wantErr: "name",
		},
		{
			name: "rule with a blank name is rejected",
			yaml: `
watch:
  - name: "   "
    expect: 10000
`,
			wantErr: "name",
		},
		{
			// Given two rules sharing a name, Then it is rejected: duplicate
			// names make notifications ambiguous.
			name: "duplicate rule names are rejected",
			yaml: `
watch:
  - name: "Air deal"
    expect: 8000
  - name: "Air deal"
    expect: 9000
`,
			wantErr: "duplicate",
		},
		{
			name: "duplicate rule names differing only by case are rejected",
			yaml: `
watch:
  - name: "Air deal"
    expect: 8000
  - name: "AIR DEAL"
    expect: 9000
`,
			wantErr: "duplicate",
		},
		{
			// Given a negative expected price, Then it is rejected.
			name: "negative expect is rejected",
			yaml: `
watch:
  - name: "Bad price"
    expect: -1
`,
			wantErr: "expect",
		},
		{
			// Given percentages outside 0..100, Then they are rejected.
			name: "negative under is rejected",
			yaml: `
watch:
  - name: "Bad under"
    expect: 10000
    under: -5
`,
			wantErr: "under",
		},
		{
			name: "under above 100 is rejected",
			yaml: `
watch:
  - name: "Bad under"
    expect: 10000
    under: 101
`,
			wantErr: "under",
		},
		{
			name: "negative over is rejected",
			yaml: `
watch:
  - name: "Bad over"
    expect: 10000
    over: -1
`,
			wantErr: "over",
		},
		{
			name: "over above 100 is rejected",
			yaml: `
watch:
  - name: "Bad over"
    expect: 10000
    over: 100.5
`,
			wantErr: "over",
		},
		{
			// Given a percentage band with no anchor price, Then it is rejected:
			// a percentage of zero is meaningless.
			name: "under without expect is rejected",
			yaml: `
watch:
  - name: "Anchorless"
    under: 10
`,
			wantErr: "expect",
		},
		{
			name: "over without expect is rejected",
			yaml: `
watch:
  - name: "Anchorless"
    over: 10
`,
			wantErr: "expect",
		},
		{
			// Given a typo'd field name, Then loading must fail loudly rather
			// than silently dropping the filter and matching everything.
			name: "unknown rule field is rejected",
			yaml: `
watch:
  - name: "Typo"
    dsik: ["512GB"]
    expect: 10000
`,
			wantErr: "dsik",
		},
		{
			name: "unknown top-level field is rejected",
			yaml: `
wathc:
  - name: "Typo"
    expect: 10000
`,
			wantErr: "wathc",
		},
		{
			// Given syntactically broken YAML, Then the parse error surfaces.
			name:    "malformed yaml is rejected",
			yaml:    "watch:\n  - name: \"unclosed\n    expect: 1\n",
			wantErr: "yaml",
		},
		{
			// Given a value of the wrong type, Then the parse error surfaces.
			name: "wrong type for expect is rejected",
			yaml: `
watch:
  - name: "Bad type"
    expect: "cheap"
`,
			wantErr: "yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given the fixture above
			path := writeTempYAML(t, tt.yaml)

			// When it is loaded
			_, err := Load(path)

			// Then loading fails with a descriptive error
			if err == nil {
				t.Fatalf("want error mentioning %q, got nil", tt.wantErr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.wantErr)) {
				t.Errorf("error %q does not mention %q", err.Error(), tt.wantErr)
			}
		})
	}
}

// TestLoadAcceptsEmptyConfigs pins that "seed nothing" is a legal config. The
// database is the source of truth after first seed, so an owner who manages
// rules purely by chat has nothing to put in the file — refusing to start over
// an empty one bricked exactly those deployments on every restart.
func TestLoadAcceptsEmptyConfigs(t *testing.T) {
	for _, tt := range []struct{ name, yaml string }{
		{"empty watch list", "watch: []\n"},
		{"missing watch key", "{}\n"},
		{"completely empty file", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(writeTempYAML(t, tt.yaml))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if len(cfg.Watch) != 0 {
				t.Errorf("want zero rules, got %d", len(cfg.Watch))
			}
		})
	}
}

func TestLoadAcceptsValidEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{
			// A Display has neither mem nor disk; a bare name must be enough.
			name: "rule with only a name is accepted",
			yaml: "watch:\n  - name: \"Any refurb\"\n",
		},
		{
			// Zero expect with zero percentages is the "no price band" case.
			name: "zero expect without percentages is accepted",
			yaml: "watch:\n  - name: \"No price band\"\n    model: \"Studio Display\"\n",
		},
		{
			name: "boundary percentages are accepted",
			yaml: "watch:\n  - name: \"Boundaries\"\n    expect: 10000\n    under: 0\n    over: 100\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a minimal but legal config, When loaded, Then no error
			if _, err := Load(writeTempYAML(t, tt.yaml)); err != nil {
				t.Errorf("want no error, got %v", err)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	// Given a path that does not exist
	path := filepath.Join(t.TempDir(), "absent.yml")

	// When it is loaded
	_, err := Load(path)

	// Then the error names the missing file
	if err == nil {
		t.Fatal("want an error for a missing file, got nil")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q should mention the path %q", err.Error(), path)
	}
}

func TestLoadOrEmpty(t *testing.T) {
	t.Run("missing file boots with an empty config", func(t *testing.T) {
		// Given a fresh /data volume with no watch.yml in it
		path := filepath.Join(t.TempDir(), "watch.yml")

		// When the startup loader runs
		cfg, missing, err := LoadOrEmpty(path)

		// Then it does not crash-loop: same result as an empty file
		if err != nil {
			t.Fatalf("a missing watch.yml must not be fatal, got: %v", err)
		}
		if !missing {
			t.Error("missing should be reported so startup can log it")
		}
		if len(cfg.Watch) != 0 {
			t.Errorf("want 0 rules, got %d", len(cfg.Watch))
		}
	})

	t.Run("existing file loads normally", func(t *testing.T) {
		path := writeTempYAML(t, "watch:\n  - name: \"a\"\n")

		cfg, missing, err := LoadOrEmpty(path)
		if err != nil {
			t.Fatalf("LoadOrEmpty returned error: %v", err)
		}
		if missing {
			t.Error("an existing file must not be reported missing")
		}
		if len(cfg.Watch) != 1 {
			t.Errorf("want 1 rule, got %d", len(cfg.Watch))
		}
	})

	t.Run("a broken file is still fatal", func(t *testing.T) {
		// A parse error must not be mistaken for "no config": silently seeding
		// nothing from a file the owner wrote is worse than refusing to start.
		path := writeTempYAML(t, "watch: [\n")

		_, _, err := LoadOrEmpty(path)
		if err == nil {
			t.Fatal("want an error for unparsable yaml, got nil")
		}
	})
}

func TestDefaultPath(t *testing.T) {
	t.Run("falls back to the container default", func(t *testing.T) {
		// Given WATCH_CONFIG is unset
		t.Setenv("WATCH_CONFIG", "")
		if err := os.Unsetenv("WATCH_CONFIG"); err != nil {
			t.Fatalf("unsetenv: %v", err)
		}

		// When the default path is requested, Then it is the baked-in default
		if got := DefaultPath(); got != "/data/watch.yml" {
			t.Errorf("want /data/watch.yml, got %q", got)
		}
	})

	t.Run("honours the WATCH_CONFIG override", func(t *testing.T) {
		// Given WATCH_CONFIG points elsewhere
		t.Setenv("WATCH_CONFIG", "/etc/bot/custom.yml")

		// When the default path is requested, Then the override wins
		if got := DefaultPath(); got != "/etc/bot/custom.yml" {
			t.Errorf("want /etc/bot/custom.yml, got %q", got)
		}
	})
}

func TestExampleConfigIsValid(t *testing.T) {
	// Given the shipped example config,
	// When it is loaded, Then it must pass every validation rule.
	// (A broken example is a broken onboarding path.)
	cfg, err := Load("testdata/example.watch.yml")
	if err != nil {
		t.Fatalf("example.watch.yml must load cleanly: %v", err)
	}
	if len(cfg.Watch) < 2 {
		t.Errorf("example should show at least 2 rules, got %d", len(cfg.Watch))
	}
}
