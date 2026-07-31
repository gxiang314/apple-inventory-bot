package runner

import (
	"time"

	"github.com/robfig/cron/v3"
)

// CronParser is the expression dialect the bot accepts: five fields plus
// @descriptors. Exported so the scheduler and the interval calculation cannot
// drift into disagreeing about what a valid expression is.
var CronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// DefaultInterval is the gap assumed when an expression cannot be parsed. It
// matches the shipped CRON_EXPR of every minute.
const DefaultInterval = time.Minute

// CronInterval is how long a deployment actually waits between scrapes.
//
// It exists so /now can decide when stored data is too old to call current
// without a second copy of the schedule: a bot checking every 30 minutes must
// not present half-hour-old prices as "now", and one checking every minute must
// not re-scrape on every command.
//
// The gap is measured by asking the parsed schedule for its next two fire times
// rather than by reading the expression, so "*/5 * * * *", "@hourly" and
// "0 */2 * * *" are all handled by the same three lines — and by the same
// parser that will really run them.
//
// now is explicit: the gap between fires is not always constant (an expression
// like "0 9 * * 1" fires weekly), and measuring from a caller-supplied instant
// keeps the result reproducible in tests.
func CronInterval(expr string, now time.Time) time.Duration {
	sched, err := CronParser.Parse(expr)
	if err != nil {
		// An unparsable expression is not this function's problem to report:
		// the scheduler logs it and falls back to the default, so returning
		// that same default keeps the two agreeing.
		return DefaultInterval
	}
	first := sched.Next(now)
	gap := sched.Next(first).Sub(first)
	if gap <= 0 {
		return DefaultInterval
	}
	return gap
}
