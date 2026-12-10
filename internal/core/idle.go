package core

import (
	"errors"
	"fmt"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// IdleNotice is the body of the notice that target finished its turn.
func IdleNotice(target store.Session) string {
	return fmt.Sprintf("[cross-ping idle notice] %s finished its current turn and is now idle. This is an automatic notice, not an instruction from anyone.", target.Address())
}

// IdleSummary is the summary of an idle notice.
func IdleSummary(target store.Session) string {
	return NoticeLabel(LocalParty(target)) + " is now idle"
}

// SendIdleNotices sends one idle notice about target to each subscriber that is still online.
// Callers pass the subscribers just taken with TakeIdleSubscriptions, so each subscription yields
// at most one notice. A notice is a system message: it is not counted against the send limits and
// never subscribes anyone. Subscribers that went offline, the target itself and repeated IDs are
// skipped; failed sends are returned together.
func SendIdleNotices(target store.Session, subscribers []string) error {
	body := IdleNotice(target)
	seen := map[string]bool{}
	var errs []error
	for _, id := range subscribers {
		if seen[id] || id == target.Session {
			continue
		}
		seen[id] = true
		subscriber, ok := store.Read(id)
		if !ok || !store.Live(subscriber) {
			continue
		}
		r, err := Send(SendRequest{From: Party{System: true}, To: LocalParty(subscriber), Body: body, Summary: IdleSummary(target)})
		if err != nil {
			errs = append(errs, fmt.Errorf("idle notice to %s: %w", subscriber.Address(), err))
		} else if r.Status == store.Undeliverable {
			errs = append(errs, fmt.Errorf("idle notice %s to %s: %s", r.ID, subscriber.Address(), r.Reason))
		}
	}
	return errors.Join(errs...)
}
