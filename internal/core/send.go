package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Limits.
const (
	bodyLimit   = 16 * 1024
	maxFiles    = 8
	pairLimit   = 20
	senderLimit = 40
	limitWindow = 10 * time.Minute
)

// now is the clock of core, replaceable in tests.
var now = func() int64 { return time.Now().UnixMilli() }

// Send checks, records and delivers one message and returns its receipt. A failed check returns an
// error and leaves no receipt. Once the receipt exists, the outcome is in the receipt; when that
// outcome cannot be recorded, Send returns an error together with a receipt whose ID names the
// created message.
func Send(r SendRequest) (Receipt, error) {
	return send(context.Background(), r, nil)
}

// Only SendStorageNotice supplies local storage metadata.
func send(ctx context.Context, r SendRequest, notice *store.StorageNotice) (Receipt, error) {
	if err := check(r); err != nil {
		return Receipt{}, err
	}
	id := r.ReceivedID
	if id == "" {
		id = store.NewMessageID()
	}
	created := now()
	summary, _ := NormalizeSummary(r.Summary) // checked above
	message := Message{ID: id, From: r.From, To: r.To, Body: r.Body, Summary: summary, StorageNotice: notice, CreatedAt: created, Status: store.Queued}
	receipt := Receipt{ID: id, From: r.From, To: r.To, CreatedAt: created, Summary: summary, StorageNotice: notice, Status: store.Queued}
	if r.ReceivedID != "" {
		message.Attachments = r.Attachments // downloaded by the adapter
		receipt.Attachments = r.Attachments // their saved paths
	}

	if r.From.System {
		if err := store.CreateReceipt(receipt); err != nil {
			return Receipt{}, err
		}
	} else {
		var previous *Receipt
		err := store.WithLock("send-limits", func() error {
			if r.ReceivedID != "" {
				if existing, ok, err := store.ReadReceipt(id); err != nil {
					return err
				} else if ok {
					previous = &existing
					return nil
				}
			}
			if err := checkLimits(r.From, r.To); err != nil {
				return err
			}
			return store.CreateReceipt(receipt)
		})
		if err != nil {
			return Receipt{}, err
		}
		// A replayed received message is delivered again only while its receipt is still queued for
		// the same recipient.
		if previous != nil && (previous.Status != store.Queued || partyKey(previous.To) != partyKey(r.To)) {
			return *previous, nil
		}
	}
	if len(r.Attachments) > 0 && r.ReceivedID == "" {
		// Outbound files are snapshotted once the receipt exists; a refused batch makes it
		// undeliverable with the snapshotter's message.
		paths, err := snapshot(id, r)
		if err != nil {
			rejected, recordErr := undeliverable(id, store.ReasonAttachmentRejected, err.Error())
			if recordErr != nil {
				return receipt, errors.Join(fmt.Errorf("Couldn't record the outcome of message %s: %w", id, recordErr), err)
			}
			return rejected, err
		}
		message.Attachments = paths // the private snapshots; the receipt keeps none
	}
	var subscriptionErr error
	if r.NotifyWhenIdle && !r.From.System {
		if err := store.AddIdleSubscription(r.To.Session, r.From.Session); err != nil {
			subscriptionErr = fmt.Errorf("couldn't save the idle notification subscription: %w", err)
		}
	}
	delivered, err := deliver(ctx, message)
	if err != nil {
		// The message exists: tell the caller its ID along with the failure.
		return receipt, errors.Join(fmt.Errorf("Couldn't record the outcome of message %s: %w", id, err), subscriptionErr)
	}
	if subscriptionErr != nil {
		return delivered, fmt.Errorf("Message %s (%s): %w", id, delivered.Status, subscriptionErr)
	}
	return delivered, nil
}

// errSenderGone refuses files from a sender that is no longer a registered online session.
var errSenderGone = errors.New("The sending session isn't a registered online session, so its files can't be sent.")

// FeishuMaxFileBytes is the largest single file the Feishu channel accepts.
const FeishuMaxFileBytes = 30_000_000

// feishuFile refuses, before it is copied, a file the Feishu channel can't take.
func feishuFile(size int64) error {
	if size > FeishuMaxFileBytes {
		return errors.New("Feishu accepts files of at most 30 MB each.")
	}
	if size == 0 {
		return errors.New("Feishu doesn't accept empty files.")
	}
	return nil
}

// snapshot copies the files of an outbound send into private snapshots and returns their paths. It
// reads the sender's record once: a sender that is not registered or no longer online gets no
// snapshot; its working directory comes from that record, never from the caller.
func snapshot(id string, r SendRequest) ([]string, error) {
	sender, ok := store.Read(r.From.Session)
	if !ok || !store.Live(sender) {
		return nil, errSenderGone
	}
	cwd := sender.Cwd
	source := r.AttachmentSource
	if source == "" {
		source = SourceCWD
	}
	request := attach.SnapshotRequest{MessageID: id, SenderSession: r.From.Session, SenderCwd: cwd,
		Paths: r.Attachments, Source: source, ReceivedBy: ReceivedBy}
	if r.To.Channel == store.ChannelFeishu {
		request.CheckFile = feishuFile
	}
	files, err := attach.Snapshot(request)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(files))
	for index, file := range files {
		paths[index] = file.Path
	}
	return paths, nil
}

// PruneReceipts prunes receipts and then the attachment folders whose receipts are gone.
func PruneReceipts(now int64) error {
	return store.PruneReceipts(now, attach.Prune)
}

// check refuses an invalid request before any receipt exists; the first failed check decides the
// error.
func check(r SendRequest) error {
	if !store.Enabled() {
		return errors.New("cross-ping is off. Run cross-ping enable first.")
	}
	if r.From.Provider == proc.ProviderChatGPT || r.To.Provider == proc.ProviderChatGPT {
		if r.From.Remote || r.To.Remote || r.ReceivedID != "" || len(r.Attachments) != 0 || r.NotifyWhenIdle {
			return errors.New("ChatGPT supports local text only, without idle notifications.")
		}
	}
	if len(r.Attachments) > maxFiles {
		return errors.New("Provide up to eight attachment file paths.")
	}
	switch r.AttachmentSource {
	case "", SourceCWD, SourceExternal:
	default:
		return fmt.Errorf("Unknown attachment source %s.", r.AttachmentSource)
	}
	if len(r.Attachments) > 0 {
		switch {
		case !r.To.Remote && r.ReceivedID == "":
			return errors.New("Local sessions exchange text. Put the local file path in the message instead.")
		case r.To.Remote && !r.To.AcceptsAttachments:
			return errors.New("Update the remote cross-ping before sending attachments.")
		case r.ReceivedID == "" && (r.From.System || r.From.Remote || !store.ValidSessionID(r.From.Session)):
			return errors.New("Only a local session can send attachments.")
		}
	}
	if len(r.Attachments) == 0 && strings.TrimSpace(r.Body) == "" {
		return errors.New("The message is empty.")
	}
	if len(r.Body) > bodyLimit {
		return errors.New("The message exceeds the 16 KB limit. Shorten it, or write it to a file and send just the path.")
	}
	if r.NotifyWhenIdle && r.To.Remote {
		return errors.New("Remote recipients don't support idle notifications.")
	}
	if !r.From.System && partyKey(r.From) == partyKey(r.To) {
		return errors.New("You can't message yourself.")
	}
	_, err := NormalizeSummary(r.Summary)
	return err
}

// partyKey identifies a party for limits and comparisons: the session ID locally, the stable
// identity key remotely.
func partyKey(p Party) string {
	switch {
	case p.System:
		return "system"
	case p.Remote && p.RemoteID != "":
		return "remote:" + p.PeerKey + "/" + p.RemoteID
	case p.Remote:
		return "remote:" + p.PeerKey
	}
	return p.Session
}

// Send-limit refusals, told apart with errors.Is from a failure to read or write state: a limit
// error matches ErrSendLimit and the one of its kind. Their text is the message shown to the
// sender.
var (
	ErrSendLimit   = errors.New("send limit reached")
	ErrPairLimit   = errors.New("pair send limit reached")
	ErrSenderLimit = errors.New("sender send limit reached")
)

type limitError struct {
	kind error
	text string
}

func (e *limitError) Error() string { return e.text }

func (e *limitError) Is(target error) bool { return target == ErrSendLimit || target == e.kind }

// checkLimits counts the receipts of the last 10 minutes; the caller holds the send-limits lock.
func checkLimits(from, to Party) error {
	sender, recipient := partyKey(from), partyKey(to)
	cutoff := now() - limitWindow.Milliseconds()
	pair, sent := 0, 0
	for _, receipt := range store.ListReceipts() {
		if receipt.CreatedAt < cutoff {
			continue
		}
		a, b := partyKey(receipt.From), partyKey(receipt.To)
		if (a == sender && b == recipient) || (a == recipient && b == sender) {
			pair++
		}
		if a == sender {
			sent++
		}
	}
	if pair >= pairLimit {
		return &limitError{ErrPairLimit, fmt.Sprintf("These two sessions exchanged %d messages in 10 minutes, which looks like an auto-reply loop, so sending is paused. Ask the user before continuing.", pair)}
	}
	if sent >= senderLimit {
		return &limitError{ErrSenderLimit, fmt.Sprintf("This session sent %d messages in 10 minutes, over the limit, so sending is paused.", sent)}
	}
	return nil
}

// deliver chooses the delivery path once the receipt exists and returns the receipt afterwards. An
// error means the outcome could not be recorded or read back; the receipt then may still be queued.
func deliver(ctx context.Context, m Message) (Receipt, error) {
	if !store.Enabled() {
		return undeliverable(m.ID, store.ReasonDisabled, "cross-ping is off.")
	}
	if m.To.Remote {
		return enqueue(m, func(r *Receipt) { r.Status = store.Pending })
	}
	wake := store.CurrentOptions().Wake
	if wake && m.To.Provider == proc.ProviderCodex {
		return deliverCodex(ctx, m)
	}
	noWake := !wake
	return enqueue(m, func(r *Receipt) {
		r.Status, r.Transport, r.NoWake = store.Pending, &store.Transport{Kind: store.TransportInbox}, noWake
	})
}

// enqueue queues m with patch applied to its receipt and records a refusal or a failed write as
// undeliverable.
func enqueue(m Message, patch ReceiptPatch) (Receipt, error) {
	err := store.Enqueue(m, patch)
	var refusal *store.Refusal
	switch {
	case errors.As(err, &refusal):
		return undeliverable(m.ID, refusal.Code, refusal.Reason)
	case err != nil:
		return undeliverable(m.ID, store.ReasonQueueFailed, "couldn't queue the message: "+err.Error())
	}
	return current(m.ID)
}

// undeliverable records a refusal; it fails when the receipt cannot be updated.
func undeliverable(id, code, reason string) (Receipt, error) {
	if _, _, err := store.UpdateReceipt(id, func(r *Receipt) {
		r.Status, r.ReasonCode, r.Reason = store.Undeliverable, code, reason
	}); err != nil {
		return Receipt{}, fmt.Errorf("couldn't record %q: %w", reason, err)
	}
	return current(id)
}

func current(id string) (Receipt, error) {
	r, ok, err := store.ReadReceipt(id)
	if err != nil {
		return Receipt{}, err
	}
	if !ok {
		return Receipt{}, fmt.Errorf("the receipt of %s is missing", id)
	}
	return r, nil
}

// UpdateReceipt is the only way other packages change a receipt.
func UpdateReceipt(id string, patch ReceiptPatch) (current Receipt, applied bool, err error) {
	return store.UpdateReceipt(id, patch)
}

// ReceivedBy reports the original recipient and saved attachment paths of a received message, for
// attach.Snapshot. ok is false when no receipt of a received message exists; err is set, with ok
// false, when the receipt exists but cannot be read.
func ReceivedBy(messageID string) (recipient string, saved []string, ok bool, err error) {
	if !strings.HasPrefix(messageID, "s") || !store.ValidMessageID(messageID) {
		return "", nil, false, nil
	}
	r, ok, err := store.ReadReceipt(messageID)
	if err != nil || !ok {
		return "", nil, false, err
	}
	return r.To.Session, r.Attachments, true, nil
}

// SaveAttachments resolves the live recipient and its working directory afresh.
// The private source paths come exclusively from its confirmed inbound receipt.
func SaveAttachments(sessionID, messageID string) ([]string, error) {
	if !store.Enabled() {
		return nil, errors.New("Run cross-ping enable first.")
	}
	self, err := Identify(&sessionID)
	if err != nil {
		return nil, err
	}
	if !store.ValidMessageID(messageID) || !strings.HasPrefix(messageID, "s") {
		return nil, errors.New("use the incoming message ID from your envelope")
	}
	r, ok, err := store.ReadReceipt(messageID)
	if err != nil {
		return nil, err
	}
	if !ok || r.ID != messageID || !r.From.Remote || r.To.Remote || r.To.System || r.To.Session != self.Session || r.Status != store.Delivered || len(r.Attachments) == 0 {
		return nil, errors.New("no delivered attachments for this message in your session")
	}
	return attach.SaveToWorkspace(self.Cwd, messageID, r.Attachments)
}
