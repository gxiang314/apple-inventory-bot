package runner

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// TuningFromEnv reads the alerting knobs, falling back to the shipped default
// for anything missing or unparsable.
func TuningFromEnv(log *slog.Logger) Tuning {
	t := DefaultTuning()
	t.HistoryWindowDays = envInt(log, "HISTORY_WINDOW_DAYS", t.HistoryWindowDays)
	t.DelistAfterMisses = envInt(log, "DELIST_AFTER_MISSES", t.DelistAfterMisses)
	t.ParseFailAlertAfter = envInt(log, "PARSE_FAIL_ALERT_AFTER", t.ParseFailAlertAfter)

	if v := strings.TrimSpace(os.Getenv("MAX_VANISH_RATIO")); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		switch {
		case err != nil:
			log.Warn("invalid MAX_VANISH_RATIO, using default", "value", v, "default", t.MaxVanishRatio)
		case f < 0 || f > 1:
			// Outside 0..1 the guard is either always or never on, which
			// silently disables a safety net the user thinks is armed.
			log.Warn("MAX_VANISH_RATIO out of range 0..1, using default", "value", v, "default", t.MaxVanishRatio)
		default:
			t.MaxVanishRatio = f
		}
	}
	return t
}

func envInt(log *slog.Logger, key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		log.Warn("invalid value, using default", "key", key, "value", v, "default", def)
		return def
	}
	return n
}
