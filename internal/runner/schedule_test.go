package runner

import (
	"testing"
	"time"
)

func TestCronInterval(t *testing.T) {
	// A Wednesday at noon, so no test sits on a boundary that makes an
	// expression fire sooner than its own period.
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		expr string
		want time.Duration
	}{
		{name: "every minute, the shipped default", expr: "*/1 * * * *", want: time.Minute},
		{name: "every five minutes", expr: "*/5 * * * *", want: 5 * time.Minute},
		{name: "every thirty minutes", expr: "*/30 * * * *", want: 30 * time.Minute},
		{name: "hourly on the hour", expr: "0 * * * *", want: time.Hour},
		{name: "an @descriptor is understood too", expr: "@hourly", want: time.Hour},
		{name: "every two hours", expr: "0 */2 * * *", want: 2 * time.Hour},
		{name: "daily", expr: "0 3 * * *", want: 24 * time.Hour},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Given a schedule / When the interval is measured
			if got := CronInterval(tc.expr, now); got != tc.want {
				t.Errorf("CronInterval(%q) = %v, want %v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestCronIntervalFallsBackOnNonsense(t *testing.T) {
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	t.Run("an unparsable expression yields the default", func(t *testing.T) {
		// Given a typo'd expression, which startCron also falls back on
		for _, expr := range []string{"", "not a cron", "*/1", "99 * * * *"} {
			// When the interval is measured / Then it matches the scheduler's
			// own fallback, so /now and the cron never disagree about the gap
			if got := CronInterval(expr, now); got != DefaultInterval {
				t.Errorf("CronInterval(%q) = %v, want the default %v", expr, got, DefaultInterval)
			}
		}
	})
}
