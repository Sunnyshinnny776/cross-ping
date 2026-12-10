package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"time"
)

// Lifetimes.
const (
	messageLifetime  = 24 * time.Hour
	receiptRetention = 48 * time.Hour
	defaultAckWindow = 180 * time.Second
)

// ErrReceiptDamaged reports a receipt file that exists but is empty or not a JSON object;
// PruneReceipts deletes such files, after which the receipt counts as missing.
var ErrReceiptDamaged = errors.New("the receipt is damaged")

// Terminal reports whether status is a terminal receipt state.
func Terminal(status string) bool {
	switch status {
	case Delivered, Posted, Accepted, Unconfirmed, Undeliverable, Expired:
		return true
	}
	return false
}

func receiptPath(id string) (string, error) {
	if !ValidMessageID(id) {
		return "", fmt.Errorf("invalid message id %q", id)
	}
	dir, err := subdir("sent")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

// ReadReceipt returns the receipt of message id. ok is false when it does not exist; err is set,
// with ok false, when it exists but is damaged (ErrReceiptDamaged) or cannot be read.
func ReadReceipt(id string) (r Receipt, ok bool, err error) {
	path, err := receiptPath(id)
	if err != nil {
		return Receipt{}, false, err
	}
	state, readErr := readRecordErr(path, &r)
	switch state {
	case recordOK:
		return r, true, nil
	case recordMissing:
		return Receipt{}, false, nil
	case recordInvalid:
		return Receipt{}, false, ErrReceiptDamaged
	}
	return Receipt{}, false, fmt.Errorf("couldn't read the receipt %s: %w", id, readErr)
}

// CreateReceipt writes a new receipt; callers creating receipts that count against the send limits
// hold the send-limits lock. It never contains a body.
func CreateReceipt(r Receipt) error {
	path, err := receiptPath(r.ID)
	if err != nil {
		return err
	}
	if r.UpdatedAt == 0 {
		r.UpdatedAt = r.CreatedAt
	}
	return WriteJSON(path, r)
}

// ListReceipts returns every readable receipt.
func ListReceipts() []Receipt {
	dir, err := subdir("sent")
	if err != nil {
		return nil
	}
	var receipts []Receipt
	for _, name := range listJSON(dir) {
		var r Receipt
		if ReadJSON(filepath.Join(dir, name), &r) && r.ID+".json" == name {
			receipts = append(receipts, r)
		}
	}
	return receipts
}

// UpdateReceipt applies patch to a fresh copy of the receipt of message id under the receipts lock
// and stores it with a new updatedAt. applied is false when the receipt is missing, terminal or
// left unchanged by patch, and always false when err is set; current is the receipt as stored
// afterwards.
func UpdateReceipt(id string, patch ReceiptPatch) (current Receipt, applied bool, err error) {
	path, err := receiptPath(id)
	if err != nil {
		return Receipt{}, false, err
	}
	err = WithLock("receipts", func() error {
		r, ok, readErr := ReadReceipt(id)
		if readErr != nil {
			return readErr
		}
		if !ok {
			return nil
		}
		current = r
		if Terminal(r.Status) {
			return nil
		}
		next := r
		next.Transport = cloneTransport(r.Transport)
		next.Attachments = append([]string(nil), r.Attachments...)
		patch(&next)
		if reflect.DeepEqual(next, r) {
			return nil
		}
		next.UpdatedAt = now()
		if writeErr := WriteJSON(path, next); writeErr != nil {
			return writeErr
		}
		current, applied = next, true
		return nil
	})
	if err != nil {
		return current, false, err
	}
	return current, applied, nil
}

func cloneTransport(t *Transport) *Transport {
	if t == nil {
		return nil
	}
	copied := *t
	return &copied
}

// Settle applies the settling rules to a copy of r at time at; the first match wins: postedAt,
// posting, completingFilesAt, age. Posting comes before a file share because it is the later stage
// of an addressed post. adapterRunning tells whether the adapter of the receipt's channel holds its
// lock; it matters only for a file share being completed and a post in progress.
func Settle(r *Receipt, at int64, adapterRunning bool) {
	if Terminal(r.Status) {
		return
	}
	switch {
	case r.PostedAt > 0:
		deadline := r.AckBy
		if deadline == 0 {
			deadline = r.PostedAt + defaultAckWindow.Milliseconds()
		}
		if at >= deadline {
			r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonNoAck, "The remote cross-ping did not confirm receipt."
		}
	case r.Posting: // the later stage wins over a file share mark left with it
		if !adapterRunning {
			r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonPostInterrupted, postInterrupted
		}
	case r.CompletingFilesAt > 0:
		// The files may have been shared. A running adapter settles this itself, also once the message
		// is 24 h old; without one the receipt waits out the window, past the 24 h lifetime too.
		if !adapterRunning && at >= r.CompletingFilesAt+fileShareWindow.Milliseconds() {
			fileShareUnconfirmed(r)
		}
	case at-r.CreatedAt > messageLifetime.Milliseconds():
		r.Status = Expired
	}
}

// postInterrupted is the reason of a post the adapter may or may not have made.
const postInterrupted = "The adapter stopped during a remote post. Check the thread before retrying."

// fileShareWindow is how long an interrupted file share is left to its adapter before it is settled.
const fileShareWindow = 180 * time.Second

// fileShareUnconfirmed settles a file share whose completion could not be confirmed. The files may be
// in the channel, so it never claims that nothing was sent. For a bot the share is the send itself.
func fileShareUnconfirmed(r *Receipt) {
	if r.To.Remote && r.To.RemoteID == "" {
		r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonPostInterrupted, postInterrupted
		return
	}
	code, service := ReasonSlackError, "Slack"
	if channelOf(r.To) == ChannelFeishu {
		code, service = ReasonFeishuError, "Feishu"
	}
	r.Status, r.ReasonCode, r.Reason = Unconfirmed, code,
		"file_share_unconfirmed: the file share couldn't be confirmed; "+service+" may already have the files."
}

// settleReceipt settles the receipt of message id under the receipts lock; it reports the receipt
// state afterwards so callers can decide what to do with the queued message.
func settleReceipt(id string, adapterRunning bool) (r Receipt, state recordState) {
	r, ok, err := ReadReceipt(id)
	switch {
	case errors.Is(err, ErrReceiptDamaged):
		return Receipt{}, recordInvalid
	case err != nil:
		return Receipt{}, recordError
	case !ok:
		return Receipt{}, recordMissing
	}
	if !Terminal(r.Status) {
		at := now()
		current, _, updateErr := UpdateReceipt(id, func(next *Receipt) { Settle(next, at, adapterRunning) })
		if updateErr != nil {
			return r, recordError
		}
		if current.ID != "" {
			r = current
		}
	}
	return r, recordOK
}
