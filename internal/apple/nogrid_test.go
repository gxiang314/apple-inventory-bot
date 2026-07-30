package apple

import (
	"errors"
	"strings"
	"testing"
)

func TestParseGridMissingOrEmptyGrid(t *testing.T) {
	// Given pages that no longer carry a usable refurb grid
	tests := []struct {
		name string
		html string
	}{
		{
			name: "bootstrap script is absent entirely",
			html: `<html><body><div role="main"><p>maintenance</p></div></body></html>`,
		},
		{
			name: "bootstrap script is present but the tiles array is empty",
			html: `<html><body><div role="main"><script>window.REFURB_GRID_BOOTSTRAP = {"tiles": []}</script></div></body></html>`,
		},
		{
			name: "page has scripts but none is the grid bootstrap",
			html: `<html><body><div role="main"><script>window.SOMETHING_ELSE = {"tiles": [{"partNumber":"X"}]}</script></div></body></html>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// When parsed
			got, err := ParseGrid(strings.NewReader(tt.html), "https://www.apple.com/tw/shop/refurbished/mac")
			// Then the caller can detect "Apple changed their page" via errors.Is
			if !errors.Is(err, ErrNoGrid) {
				t.Fatalf("got err %v, want ErrNoGrid", err)
			}
			if got != nil {
				t.Errorf("got %d products, want nil on ErrNoGrid", len(got))
			}
		})
	}
}
