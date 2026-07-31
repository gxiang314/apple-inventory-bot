package command

import "testing"

// The boundary tests elsewhere in this package derive their inputs from the
// constants they check — `{length: MaxNameLen}` and `{length: MaxNameLen + 1}`.
// That proves the boundary is self-consistent, never that it sits where it was
// agreed: raise MaxRules to 100000 and those tests still pass, while the
// per-product-per-tick scan the cap exists to bound grows by three orders of
// magnitude on one chat message.
//
// So these pin the literals. If a cap genuinely needs to move, this test is the
// deliberate step that says so out loud.
func TestCapsAreWhereTheyWereAgreed(t *testing.T) {
	tests := []struct {
		name string
		got  int
		want int
		why  string
	}{
		{
			"MaxRules", MaxRules, 100,
			"rules are scanned per product on every cron tick",
		},
		{
			"MaxElements", MaxElements, 20,
			"mem/disk/keywords are scanned per rule per product",
		},
		{
			"MaxNameLen", MaxNameLen, 64,
			"names are echoed into every alert, against Telegram's 4096-char limit",
		},
		{
			"MaxValueLen", MaxValueLen, 32,
			"filter values are compared per product",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given the shipped cap
			// When compared against the value agreed with the user
			// Then they match, or someone widened a limit without saying so
			if tt.got != tt.want {
				t.Errorf("%s = %d, want %d (%s). Changing a cap is a deliberate act: "+
					"update this test in the same commit and say why.",
					tt.name, tt.got, tt.want, tt.why)
			}
		})
	}
}
