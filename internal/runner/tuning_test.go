package runner

import (
	"io"
	"log/slog"
	"testing"
)

func TestTuningFromEnv(t *testing.T) {
	def := DefaultTuning()

	tests := []struct {
		name string
		env  map[string]string
		want Tuning
	}{
		{
			name: "an empty environment yields the shipped defaults",
			env:  map[string]string{},
			want: def,
		},
		{
			name: "every knob set is honoured",
			env: map[string]string{
				"HISTORY_WINDOW_DAYS":    "30",
				"DELIST_AFTER_MISSES":    "5",
				"MAX_VANISH_RATIO":       "0.25",
				"PARSE_FAIL_ALERT_AFTER": "2",
			},
			want: Tuning{HistoryWindowDays: 30, DelistAfterMisses: 5, MaxVanishRatio: 0.25, ParseFailAlertAfter: 2},
		},
		{
			name: "unparsable values fall back rather than taking the bot down",
			env: map[string]string{
				"HISTORY_WINDOW_DAYS":    "ninety",
				"DELIST_AFTER_MISSES":    "",
				"MAX_VANISH_RATIO":       "half",
				"PARSE_FAIL_ALERT_AFTER": "3.5",
			},
			want: def,
		},
		{
			name: "a vanish ratio outside 0..1 is rejected, since it silently disables the guard",
			env:  map[string]string{"MAX_VANISH_RATIO": "50"},
			want: def,
		},
		{
			name: "a non-positive count is rejected — zero misses would delist everything instantly",
			env:  map[string]string{"DELIST_AFTER_MISSES": "0", "HISTORY_WINDOW_DAYS": "-1"},
			want: def,
		},
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given the environment for this case
			for _, k := range []string{"HISTORY_WINDOW_DAYS", "DELIST_AFTER_MISSES", "MAX_VANISH_RATIO", "PARSE_FAIL_ALERT_AFTER"} {
				t.Setenv(k, tt.env[k])
			}

			// When the tuning is read
			got := TuningFromEnv(log)

			// Then it matches the expected values
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
