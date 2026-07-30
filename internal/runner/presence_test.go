package runner

import (
	"strings"
	"testing"

	"github.com/gxiang314/apple-inventory-bot/internal/apple"
	"github.com/gxiang314/apple-inventory-bot/internal/config"
)

// A machine that stops matching — because the user narrowed a rule, not because
// it sold — is still sitting on Apple's grid. Reporting it SOLD is a lie, and it
// wipes the tracking state for something still on sale.
func TestPresenceIsAboutTheGridNotTheRules(t *testing.T) {
	onSale := product("STILLHERE", 44000) // a deal, so a delisting would be announced
	other := product("OTHER1", 49000)     // keeps matching, so guard 2 stays disarmed

	// The machine is present in every scrape, without exception.
	grid := []apple.Product{onSale, other}
	f := &fakeFetcher{calls: []fetchResult{
		{products: grid}, {products: grid}, {products: grid}, {products: grid},
	}}
	n := &fakeNotifier{}

	broad := watchRule()
	r, _, clock := newRunner(t, f, n, []config.Rule{broad})

	// Given the user watched both machines and they were recorded
	runOnce(t, r, clock)

	// When the user narrows the rule so one machine no longer matches
	narrow := watchRule()
	narrow.Keywords = []string{"OTHER1"} // only OTHER1's title carries this
	r.Rules = []config.Rule{narrow}

	// And several more scrapes run, with the machine still on the grid
	runOnce(t, r, clock)
	runOnce(t, r, clock)
	runOnce(t, r, clock)

	// Then it must never be announced as sold — it never left the store
	if strings.Contains(n.joined(), "STILLHERE") && strings.Contains(n.joined(), "SOLD") {
		t.Errorf("announced a machine as SOLD while it was on the grid in every scrape:\n%s", n.joined())
	}
}
