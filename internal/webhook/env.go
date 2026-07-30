package webhook

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// FromEnv builds the command webhook from the environment.
//
// It returns (nil, nil) — commands disabled — only when TELEGRAM_OWNER_ID is
// unset, since a bot with no configured owner has nobody to authorize. Every
// other bad configuration is a startup error:
//
//   - a missing secret must never fall through to a runtime comparison, where an
//     empty expected value makes a request sending no header compare equal;
//   - an unparsable or zero owner id must not silently become "authorize nobody"
//     or, worse, be papered over with a default.
//
// TELEGRAM_CHAT_ID is deliberately not consulted. It is the notification
// DESTINATION and may be a group or channel id, which is not a user id and
// therefore can never match message.from.id.
func FromEnv(ex Executor, sender Sender, log *slog.Logger) (*Handler, error) {
	rawOwner := strings.TrimSpace(os.Getenv("TELEGRAM_OWNER_ID"))
	if rawOwner == "" {
		log.Warn("TELEGRAM_OWNER_ID is not set, chat commands are disabled")
		return nil, nil
	}
	ownerID, err := strconv.ParseInt(rawOwner, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("TELEGRAM_OWNER_ID is not a number: %w", err)
	}
	if ownerID == 0 {
		return nil, errors.New("TELEGRAM_OWNER_ID must not be zero: it is the only authorized sender")
	}

	secret := strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET"))
	// No public URL to be called on means updates have to be fetched instead,
	// and a bot with no HTTP route to guard needs no secret to guard it.
	polling := strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_URL")) == ""
	h, err := New(Config{
		Secret:   secret,
		OwnerID:  ownerID,
		Polling:  polling,
		Executor: ex,
		Sender:   sender,
		Log:      log,
	})
	if err != nil {
		return nil, err
	}
	if polling {
		log.Info("chat commands enabled", "owner", ownerID, "transport", "polling")
	} else {
		// A fingerprint, never the secret: enough to confirm which value is loaded.
		log.Info("chat commands enabled", "owner", ownerID, "transport", "webhook", "secret_fp", Fingerprint(secret))
	}
	return h, nil
}
