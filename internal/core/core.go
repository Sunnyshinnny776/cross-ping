// Package core holds cross-ping's business logic: identity, recipient resolution, sending and
// delivery, receipts and summaries, idle notices and file reservations.
package core

import (
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Message, party and receipt records are defined by the store.
type (
	Party        = store.Party
	Message      = store.Message
	Receipt      = store.Receipt
	ReceiptPatch = store.ReceiptPatch
)

// SendRequest is one message to send.
type SendRequest struct {
	From           Party
	To             Party
	Body           string
	Summary        string   // one plain-text line, or "" for none
	Attachments    []string // paths as given by the sender, or downloaded paths with ReceivedID
	NotifyWhenIdle bool
	ReceivedID     string // s… ID of a message received from Slack

	// AttachmentSource is SourceCWD (also when empty) or SourceExternal; only the MCP tool
	// share_files may use SourceExternal.
	AttachmentSource string
}

// Attachment sources.
const (
	SourceCWD      = "cwd"
	SourceExternal = "external"
)

// TakeIdleSubscriptions takes the one-shot idle subscriptions of target; it renames and deletes
// files, which can fail.
func TakeIdleSubscriptions(target string) ([]string, error) {
	return store.TakeIdleSubscriptions(target)
}
