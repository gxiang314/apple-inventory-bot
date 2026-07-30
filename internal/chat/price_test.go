package chat

import "testing"

// TestFormatPrice moved here with the renderers. Currency formatting is a
// property of the money, not of the platform.
func TestFormatPrice(t *testing.T) {
	tests := []struct {
		name     string
		amount   float64
		currency string
		want     string
	}{
		{"zero renders as zero with no separators", 0, "TWD", "NT$0"},
		{"three digits need no separator", 999, "TWD", "NT$999"},
		{"exactly one thousand gets one separator", 1000, "TWD", "NT$1,000"},
		{"five-digit price gets one separator", 19600, "TWD", "NT$19,600"},
		{"seven-digit price gets two separators", 1234567, "TWD", "NT$1,234,567"},
		{"non-whole value keeps two decimals", 1234.5, "TWD", "NT$1,234.50"},
		{"non-whole value rounds to two decimals", 999.994, "TWD", "NT$999.99"},

		// Apple's JSON carries an ISO code, never a symbol. These pin the
		// mapping so a raw "TWD19,600" can never reach a notification again.
		{"ISO code maps to the store's symbol", 19600, "USD", "US$19,600"},
		{"another mapped currency", 19600, "JPY", "¥19,600"},
		{"unmapped currency falls back to its ISO code", 19600, "CHF", "CHF19,600"},
		{"empty currency renders bare number", 19600, "", "19,600"},
		{"a negative amount keeps its sign ahead of the symbol's number", -1500, "TWD", "NT$-1,500"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given a raw amount and a currency code
			// When formatting it for display
			got := formatPrice(tt.amount, tt.currency)
			// Then it carries thousands separators and drops decimals when whole
			if got != tt.want {
				t.Errorf("formatPrice(%v, %q) = %q, want %q", tt.amount, tt.currency, got, tt.want)
			}
		})
	}
}
