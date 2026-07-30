package main

import (
	"testing"
)

func TestEnvFallback(t *testing.T) {
	// Given a variable that is unset, blank, whitespace, or set
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "an unset variable uses the default", value: "", want: "fallback"},
		{name: "a whitespace-only value uses the default", value: "   ", want: "fallback"},
		{name: "a real value wins and is trimmed", value: "  chosen  ", want: "chosen"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SOME_KNOB", tt.value)

			// When read with a default
			got := env("SOME_KNOB", "fallback")

			// Then the expected value comes back
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
