package match_test

import (
	"os"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
	"github.com/gxiang314/apple-inventory-bot/internal/match"
)

// The shipped example is what users copy to start. A rule whose attribute
// values Apple never emits loads without complaint and then silently matches
// nothing forever — the worst failure for a monitoring tool, because it looks
// like "no stock" rather than "broken config". This pins every filter value in
// the example against the vocabulary of a real captured store page.
func TestExampleConfigUsesRealAppleValues(t *testing.T) {
	cfg, err := config.Load("../config/testdata/example.watch.yml")
	if err != nil {
		t.Fatalf("shipped example does not load: %v", err)
	}

	f, err := os.Open("../../testdata/refurb_grid.html")
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()
	products, err := apple.ParseGrid(f, "https://www.apple.com")
	if err != nil {
		t.Fatalf("parsing fixture: %v", err)
	}

	// Vocabulary Apple actually emits, harvested from the real page.
	models := map[string]bool{}
	screens := map[string]bool{}
	mems := map[string]bool{}
	disks := map[string]bool{}
	for _, p := range products {
		models[p.Model] = true
		screens[p.Screen] = true
		if p.Mem != "" {
			mems[p.Mem] = true
		}
		if p.Disk != "" {
			disks[p.Disk] = true
		}
	}

	// Values the store is known to use beyond what this single capture holds.
	// A capture is one moment of stock, not the whole catalogue.
	for _, m := range []string{"macbookair", "macmini", "macstudio"} {
		models[m] = true
	}
	for _, s := range []string{"13inch", "14inch", "15inch", "16inch", "24inch", "27inch"} {
		screens[s] = true
	}
	for _, m := range []string{"16gb", "24gb", "32gb", "36gb", "48gb", "128gb"} {
		mems[m] = true
	}
	for _, d := range []string{"256gb", "512gb", "1tb", "2tb", "4tb", "8tb"} {
		disks[d] = true
	}

	for _, r := range cfg.Watch {
		t.Run(r.Name, func(t *testing.T) {
			// Given a rule from the example users are told to copy
			// When each filter value is checked against Apple's vocabulary
			// Then none of them can be a value Apple never emits
			if r.Model != "" && !models[r.Model] {
				t.Errorf("model %q is not a value Apple emits (spaces are the usual cause)", r.Model)
			}
			if r.Screen != "" && !screens[r.Screen] {
				t.Errorf("screen %q is not a value Apple emits", r.Screen)
			}
			for _, m := range r.Mem {
				if !mems[m] {
					t.Errorf("mem %q is not a value Apple emits", m)
				}
			}
			for _, d := range r.Disk {
				if !disks[d] {
					t.Errorf("disk %q is not a value Apple emits", d)
				}
			}
		})
	}
}

// At least one example rule must match a real product, proving the example is
// wired to reality rather than merely well-formed.
func TestExampleConfigMatchesRealProducts(t *testing.T) {
	cfg, err := config.Load("../config/testdata/example.watch.yml")
	if err != nil {
		t.Fatalf("shipped example does not load: %v", err)
	}
	f, err := os.Open("../../testdata/refurb_grid.html")
	if err != nil {
		t.Fatalf("opening fixture: %v", err)
	}
	defer f.Close()
	products, err := apple.ParseGrid(f, "https://www.apple.com")
	if err != nil {
		t.Fatalf("parsing fixture: %v", err)
	}

	// Given the shipped rules and a real captured page
	// When every product is matched against every rule
	// Then the model filter alone must select something
	for _, r := range cfg.Watch {
		relaxed := config.Rule{Name: r.Name, Model: r.Model}
		for _, p := range products {
			if match.Matches(p, relaxed) {
				t.Logf("rule %q selects %s (%s)", r.Name, p.PartNumber, p.Title)
				return
			}
		}
	}
	t.Error("no example rule matches any product on a real page, even ignoring price and specs")
}
