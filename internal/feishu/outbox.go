package feishu

import (
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// claimOutbox returns this channel's pending outbound messages. It never holds the queue
// lock over network calls: the receipt's posting intent guards each attempt.
func claimOutbox() ([]core.Message, error) {
	claim, messages, err := store.ClaimOutboxFor(store.ChannelFeishu)
	if claim != nil {
		claim.Abort()
	}
	return messages, err
}
