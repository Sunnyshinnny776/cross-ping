package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

// Queue directories.
const (
	inboxDir         = "inbox"
	claimedDir       = "claimed"
	outboxDir        = "outbox"
	outboxClaimedDir = "outbox-claimed"
)

// outbox is the queue of one remote channel: its directories, the lock its consumer takes on them
// and the state lock its adapter holds while it runs.
type outbox struct{ queue, claimed, lock, adapter string }

// outboxes by channel; channels lists them in a fixed order for sweeps.
var (
	outboxes = map[string]outbox{
		ChannelSlack:  {outboxDir, outboxClaimedDir, "outbox", "adapter"},
		ChannelFeishu: {"outbox-feishu", "outbox-feishu-claimed", "outbox-feishu", "feishu-adapter"},
	}
	channels = []string{ChannelSlack, ChannelFeishu}
)

// channelOf is the channel of a remote party: Slack when it names none.
func channelOf(p Party) string {
	if p.Channel == "" {
		return ChannelSlack
	}
	return p.Channel
}

// Claim holds an inbox or the outbox between claiming and confirming.
type Claim struct {
	lock     *Lock
	claimed  string // the claimed directory
	messages []Message
}

// ClaimInbox claims the inbox of session id: it moves new messages to claimed/<id>/ and returns
// every claimed message that is still deliverable. A nil claim means there is nothing to deliver or
// another consumer holds the inbox; otherwise the caller must Confirm or Abort it.
func ClaimInbox(id string) (*Claim, []Message, error) {
	if !ValidSessionID(id) {
		return nil, nil, fmt.Errorf("invalid session id %q", id)
	}
	return claim("inbox-"+id, []string{inboxDir, id}, []string{claimedDir, id})
}

// ClaimOutbox claims the outbox for the Slack adapter, its only consumer.
func ClaimOutbox() (*Claim, []Message, error) {
	return ClaimOutboxFor(ChannelSlack)
}

// ClaimOutboxFor claims the outbox of channel for its adapter, the outbox's only consumer.
func ClaimOutboxFor(channel string) (*Claim, []Message, error) {
	o, ok := outboxes[channel]
	if !ok {
		return nil, nil, fmt.Errorf("unknown remote channel %q", channel)
	}
	return claim(o.lock, []string{o.queue}, []string{o.claimed})
}

// claim takes the queue's lock without waiting, moves new messages to the claimed directory and
// settles them. Posting receipts are left to the adapter, which is the outbox's consumer.
func claim(lockName string, queue, claimedParts []string) (*Claim, []Message, error) {
	lock, ok, err := TryLock(lockName)
	if err != nil || !ok {
		return nil, nil, err
	}
	return claimLocked(lock, queue, claimedParts, false)
}

// claimLocked claims with lock already taken: a returned claim keeps the lock, an error releases it,
// and nothing to deliver releases it too unless keepWhenEmpty, for a caller that inspects the queue
// further and then releases it itself.
func claimLocked(lock *Lock, queue, claimedParts []string, keepWhenEmpty bool) (*Claim, []Message, error) {
	release := true
	defer func() {
		if release {
			lock.Release()
		}
	}()
	from, err := subdir(queue...)
	if err != nil {
		return nil, nil, err
	}
	claimed, err := subdir(claimedParts...)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range listJSON(from) {
		target := filepath.Join(claimed, name)
		if _, err := os.Lstat(target); err == nil {
			continue
		}
		if err := os.Rename(filepath.Join(from, name), target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("couldn't claim %s: %w", name, err)
		}
	}
	messages := settleQueue(claimed, true)
	if queue[0] == inboxDir {
		sortInbox(messages)
	}
	if len(messages) == 0 {
		release = !keepWhenEmpty
		return nil, nil, nil
	}
	release = false
	return &Claim{lock: lock, claimed: claimed, messages: messages}, messages, nil
}

// sortInbox puts claimed inbox messages in the order they were accepted: by queue position; files
// written before positions existed (0) come first, ordered by creation time and ID.
func sortInbox(messages []Message) {
	sort.SliceStable(messages, func(i, j int) bool {
		a, b := messages[i], messages[j]
		if a.Seq != b.Seq {
			return a.Seq < b.Seq
		}
		if a.CreatedAt != b.CreatedAt {
			return a.CreatedAt < b.CreatedAt
		}
		return a.ID < b.ID
	})
}

// inboxSequence is the file in inbox/<id>/ holding the last position given there; it is not a
// message, so listings, counts and claims skip it.
const inboxSequence = ".sequence"

type sequence struct {
	Last int64 `json:"last"`
}

var errPositionsExhausted = errors.New("the inbox has used every queue position")

// inboxPosition returns the queue position for message id in the inbox of session. A copy of the
// same message already in the claimed or inbox directory keeps its position; claimed reports a copy
// in the claimed directory. Otherwise the next number is taken from the inbox's counter, which is
// written before the message, so a failed write skips a number but never reuses one. A missing
// counter, or one without a positive last position, is rebuilt from the highest position of the
// queued messages; an I/O error, while reading the counter or rebuilding it, fails the write rather
// than numbering from an incomplete view. The caller holds inbox-<session>, and the inbox directory
// exists.
func inboxPosition(session, id string) (seq int64, claimed bool, err error) {
	root, err := paths.StateDir()
	if err != nil {
		return 0, false, err
	}
	inbox, claimedPath := filepath.Join(root, inboxDir, session), filepath.Join(root, claimedDir, session)
	for _, dir := range []string{claimedPath, inbox} {
		queued, ok, err := readQueued(filepath.Join(dir, id+".json"))
		if err != nil {
			return 0, false, err
		}
		if ok && queued.ID == id {
			return queued.Seq, dir == claimedPath, nil
		}
	}
	counter := filepath.Join(inbox, inboxSequence)
	last, ok, err := readSequence(counter)
	if err != nil {
		return 0, false, err
	}
	if !ok {
		if last, err = highestPosition(claimedPath, inbox); err != nil {
			return 0, false, err
		}
	}
	if last == math.MaxInt64 {
		return 0, false, errPositionsExhausted
	}
	last++
	if err := WriteJSON(counter, sequence{last}); err != nil {
		return 0, false, err
	}
	return last, false, nil
}

// readSequence reads an inbox counter: ok is false when it is missing or holds no positive last
// position, which the caller rebuilds; any other read failure is returned.
func readSequence(path string) (last int64, ok bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var content struct {
		Last *int64 `json:"last"`
	}
	if json.Unmarshal(data, &content) != nil || content.Last == nil || *content.Last <= 0 {
		return 0, false, nil
	}
	return *content.Last, true, nil
}

// readQueued reads a queued message file: ok is false when it is missing or is not a message (it is
// never delivered); any other read failure is returned.
func readQueued(path string) (m Message, ok bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Message{}, false, nil
	}
	if err != nil {
		return Message{}, false, err
	}
	if json.Unmarshal(data, &m) != nil || !ValidMessageID(m.ID) || m.Seq < 0 {
		return Message{}, false, nil
	}
	return m, true, nil
}

// highestPosition is the highest position among the messages queued in dirs; a directory or a
// message that can't be read is an error, never skipped.
func highestPosition(dirs ...string) (int64, error) {
	var highest int64
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".json") || !entry.Type().IsRegular() {
				continue
			}
			queued, ok, err := readQueued(filepath.Join(dir, entry.Name()))
			if err != nil {
				return 0, err
			}
			if ok {
				highest = max(highest, queued.Seq)
			}
		}
	}
	return highest, nil
}

// settleQueue reads the message files of dir, settles their receipts and deletes the files that can
// no longer be delivered. It returns the deliverable messages. The caller holds the queue's lock.
func settleQueue(dir string, adapterRunning bool) []Message {
	var deliverable []Message
	for _, name := range listJSON(dir) {
		file := filepath.Join(dir, name)
		var message Message
		if !ReadJSON(file, &message) || !ValidMessageID(message.ID) || message.ID+".json" != name {
			continue // not a message this version understands; never delivered
		}
		receipt, state := settleReceipt(message.ID, adapterRunning)
		switch state {
		case recordMissing:
			removeFile(file) // its state could never be recorded
			continue
		case recordInvalid, recordError:
			continue // retried next round; PruneReceipts removes a damaged receipt first
		}
		if Terminal(receipt.Status) {
			removeFile(file)
			continue
		}
		if receipt.Status == Queued && message.To.Remote {
			// Enqueue wrote the message but didn't get to move its receipt on: finish it.
			if _, completed := completeOutbound(message); !completed {
				continue // left on disk; retried by the next claim, or settled once it expires
			}
		}
		deliverable = append(deliverable, message)
	}
	return deliverable
}

// completeOutbound moves the queued receipt of an outbox message to pending, as the Enqueue that
// wrote the message intended: only while the fresh receipt is still queued, has no post in progress
// or done, and names the same sender and recipient as the message. The caller holds the outbox
// lock, so no Enqueue of it is in progress. ok is false when the receipt stays queued.
func completeOutbound(m Message) (Receipt, bool) {
	r, _, err := UpdateReceipt(m.ID, func(r *Receipt) {
		if r.Status == Queued && !r.Posting && r.PostedAt == 0 && sameIdentity(r.From, m.From) && sameIdentity(r.To, m.To) {
			r.Status = Pending
		}
	})
	return r, err == nil && r.Status == Pending
}

// sameIdentity compares the stable identity of two parties, not their display fields.
func sameIdentity(a, b Party) bool {
	return a.System == b.System && a.Remote == b.Remote && a.Session == b.Session &&
		(!a.Remote || channelOf(a) == channelOf(b)) && a.PeerKey == b.PeerKey && a.RemoteID == b.RemoteID
}

// Confirm marks the claimed messages delivered with transport kind, deletes their files and
// releases the claim. A message whose receipt cannot be updated keeps its file for the next
// consumer.
func (c *Claim) Confirm(transport string) error {
	if c == nil {
		return nil
	}
	defer c.lock.Release()
	var firstErr error
	for _, message := range c.messages {
		_, _, err := UpdateReceipt(message.ID, func(r *Receipt) {
			r.Status, r.Transport = Delivered, &Transport{Kind: transport}
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removeFile(filepath.Join(c.claimed, message.ID+".json"))
	}
	return firstErr
}

// Abort keeps the claimed messages for the next consumer and releases the claim.
func (c *Claim) Abort() {
	if c != nil {
		c.lock.Release()
	}
}

// PendingCount is the number of undelivered messages of session id: its inbox plus its claimed
// directory, read without a lock.
func PendingCount(id string) int {
	if !ValidSessionID(id) {
		return 0
	}
	root, err := paths.StateDir()
	if err != nil {
		return 0
	}
	return len(listJSON(filepath.Join(root, inboxDir, id))) + len(listJSON(filepath.Join(root, claimedDir, id)))
}

// OldestPending is the ID of the first undelivered message of session id in queue order, from its
// claimed directory and inbox, read without a lock. A waker compares it to tell a new batch from
// one it has already woken the session for.
func OldestPending(id string) (string, bool) {
	if !ValidSessionID(id) {
		return "", false
	}
	root, err := paths.StateDir()
	if err != nil {
		return "", false
	}
	var messages []Message
	for _, dir := range []string{filepath.Join(root, claimedDir, id), filepath.Join(root, inboxDir, id)} {
		for _, name := range listJSON(dir) {
			var m Message
			if ReadJSON(filepath.Join(dir, name), &m) && ValidMessageID(m.ID) && m.ID+".json" == name {
				messages = append(messages, m)
			}
		}
	}
	if len(messages) == 0 {
		return "", false
	}
	sortInbox(messages)
	return messages[0].ID, true
}

// Refusal is why a message could not be queued; the caller records it as an undeliverable receipt.
type Refusal struct {
	Code   string // reason code
	Reason string
}

func (r *Refusal) Error() string { return r.Reason }

// Enqueue writes m to its recipient's inbox, or to the outbox for a remote recipient, under that
// queue's lock; an inbox message gets its queue position there, after re-checking that cross-ping
// is enabled, that a local recipient is online and that the receipt exists and is not terminal.
// patch, when not nil, is applied to the receipt inside the lock after the message is written. It
// returns a *Refusal when the message must not be queued and an error when the receipt or the
// message cannot be read or written.
func Enqueue(m Message, patch ReceiptPatch) error {
	var lockName string
	var dir []string
	if m.To.Remote {
		o, ok := outboxes[channelOf(m.To)]
		if !ok {
			return &Refusal{ReasonQueueFailed, fmt.Sprintf("unknown remote channel %q", m.To.Channel)}
		}
		lockName, dir = o.lock, []string{o.queue}
	} else {
		if !ValidSessionID(m.To.Session) {
			return fmt.Errorf("invalid target session id %q", m.To.Session)
		}
		lockName, dir = "inbox-"+m.To.Session, []string{inboxDir, m.To.Session}
	}
	return WithLock(lockName, func() error {
		if !Enabled() {
			return &Refusal{ReasonDisabled, "cross-ping is off."}
		}
		if !m.To.Remote {
			if session, ok := Read(m.To.Session); !ok || !Live(session) {
				return &Refusal{ReasonTargetOffline, "the target session is offline"}
			}
		}
		r, ok, err := ReadReceipt(m.ID)
		switch {
		case err != nil:
			return err
		case !ok:
			return fmt.Errorf("the receipt of %s is missing", m.ID)
		case Terminal(r.Status):
			return nil
		}
		queue, err := subdir(dir...)
		if err != nil {
			return err
		}
		claimed := false
		if !m.To.Remote {
			if m.Seq, claimed, err = inboxPosition(m.To.Session, m.ID); err != nil {
				return err
			}
		}
		// The message first, then the receipt: a receipt the patch moves on (to pending) always has
		// its message on disk. A crash between the two leaves the message queued under a queued
		// receipt, which consumers deliver and a replay of the same ID completes. A message this
		// call created is removed again when the receipt can't be updated, so nothing stays queued
		// that the caller is about to record as refused.
		file := filepath.Join(queue, m.ID+".json")
		created := false
		if !claimed { // a claimed copy is already queued; a second copy would deliver it twice
			_, statErr := os.Lstat(file)
			created = errors.Is(statErr, os.ErrNotExist)
			if err := WriteJSON(file, m); err != nil {
				return err
			}
		}
		if patch != nil {
			if _, _, err := UpdateReceipt(m.ID, patch); err != nil {
				if created {
					removeFile(file)
				}
				return err
			}
		}
		return nil
	})
}

// sessionDirs lists the session IDs that have a directory under the state subdirectory kind.
func sessionDirs(kind string) []string {
	root, err := paths.StateDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(root, kind))
	if err != nil {
		return nil
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && ValidSessionID(entry.Name()) && !strings.HasPrefix(entry.Name(), ".") {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}
