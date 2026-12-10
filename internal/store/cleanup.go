package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

const debrisAge = time.Hour

// abandonQueueLocked marks every message in the given queue directories undeliverable with code and
// reason, deletes the files and removes the directories when empty. A message whose receipt cannot
// be updated keeps its file, so a later cleanup retries it, and the error is returned. The caller
// holds the queue's lock.
func abandonQueueLocked(dirs []string, code, reason string) error {
	var errs []error
	for _, dir := range dirs {
		for _, name := range listJSON(dir) {
			file := filepath.Join(dir, name)
			errs = append(errs, settleAndRemove(file, func(r *Receipt) {
				r.Status, r.ReasonCode, r.Reason = Undeliverable, code, reason
			}))
		}
		if len(listJSON(dir)) == 0 {
			removeFile(filepath.Join(dir, inboxSequence)) // no message left to order
		}
		os.Remove(dir) // only succeeds when empty
	}
	return errors.Join(errs...)
}

// settleAndRemove applies patch to the receipt of the message in file and deletes the file, unless
// the receipt update fails: then the file stays for a retry and the error is returned. A file that
// is not a readable message has no receipt to record and is deleted.
func settleAndRemove(file string, patch ReceiptPatch) error {
	var message Message
	if ReadJSON(file, &message) && ValidMessageID(message.ID) {
		if _, _, err := UpdateReceipt(message.ID, patch); err != nil {
			return fmt.Errorf("kept %s: %w", filepath.Base(file), err)
		}
	}
	return removeFile(file)
}

func sessionQueueDirs(id string) []string {
	root, err := paths.StateDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(root, inboxDir, id), filepath.Join(root, claimedDir, id)}
}

// AbandonOffline cleans up a session that ended without a session-end event: it tries the inbox
// lock once, re-checks that the session is offline, then abandons its inbox and deletes its idle
// subscriptions and watcher ownership.
func AbandonOffline(id string) error {
	if !ValidSessionID(id) {
		return nil
	}
	lock, ok, err := TryLock("inbox-" + id)
	if err != nil || !ok {
		return err
	}
	defer lock.Release()
	if session, ok := Read(id); ok && Live(session) {
		return nil
	}
	err = abandonQueueLocked(sessionQueueDirs(id), ReasonTargetEnded, "the target session has ended")
	clearCodexWake(id)
	clearSubscriptions(id)
	DropWatcher(id)
	return err
}

// EndSession performs session end, each step independent of the others: remove the record, abandon
// the inbox, release the reservations, delete idle subscriptions and watcher ownership.
func EndSession(id string) error {
	if !ValidSessionID(id) {
		return nil
	}
	var errs []error
	errs = append(errs, RemoveSession(id))
	errs = append(errs, WithLock("inbox-"+id, func() error {
		return abandonQueueLocked(sessionQueueDirs(id), ReasonTargetEnded, "the target session has ended")
	}))
	errs = append(errs, ReleaseReservations(id))
	errs = append(errs, clearCodexWake(id))
	clearSubscriptions(id)
	DropWatcher(id)
	return errors.Join(errs...)
}

// Sweep settles queued messages and cleans up offline sessions, the outbox and debris. Locks that
// are busy are skipped and retried by a later sweep; cleanup errors are returned after every
// session has been tried.
func Sweep() error {
	if _, err := subdir(); err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, kind := range []string{inboxDir, claimedDir, subscriptionsDir} {
		for _, id := range sessionDirs(kind) {
			ids[id] = true
		}
	}
	var errs []error
	for id := range ids {
		if session, ok := Read(id); ok && Live(session) {
			sweepInbox(id)
		} else {
			errs = append(errs, AbandonOffline(id))
		}
	}
	sweepOutbox()
	removeDebris()
	return errors.Join(errs...)
}

func sweepInbox(id string) {
	lock, ok, err := TryLock("inbox-" + id)
	if err != nil || !ok {
		return
	}
	defer lock.Release()
	for _, dir := range sessionQueueDirs(id) {
		settleQueue(dir, true)
	}
}

// adapterLock tries the state lock of channel's adapter once; running is true when that adapter
// holds it. The caller releases the returned lock, if any, after settling.
func adapterLock(channel string) (lock *Lock, running bool) {
	lock, ok, err := TryLock(outboxes[channel].adapter)
	if err != nil || !ok {
		return nil, true
	}
	return lock, false
}

// adapterLocks tries every channel's adapter lock; running tells, by channel, whether its adapter
// runs. The caller releases the returned locks after settling.
func adapterLocks() (locks []*Lock, running map[string]bool) {
	running = map[string]bool{}
	for _, channel := range channels {
		lock, busy := adapterLock(channel)
		locks, running[channel] = append(locks, lock), busy
	}
	return locks, running
}

func sweepOutbox() {
	for _, channel := range channels {
		sweepChannel(channel)
	}
}

func sweepChannel(channel string) {
	o := outboxes[channel]
	adapter, running := adapterLock(channel)
	defer adapter.Release()
	lock, ok, err := TryLock(o.lock)
	if err != nil || !ok {
		return
	}
	defer lock.Release()
	root, err := paths.StateDir()
	if err != nil {
		return
	}
	for _, kind := range []string{o.queue, o.claimed} {
		settleQueue(filepath.Join(root, kind), running)
	}
}

var temporaryName = regexp.MustCompile(`\.[0-9]+\.[0-9a-f]{8}\.tmp$`)

// coreDirs are the state subdirectories that belong to core; the sweep never touches the others.
var coreDirs = []string{codexWakesDir, "sessions", inboxDir, claimedDir, outboxDir, outboxClaimedDir,
	outboxes[ChannelFeishu].queue, outboxes[ChannelFeishu].claimed, "sent", subscriptionsDir, "reservations", "locks"}

// removeDebris deletes old temporary and taken files and the lock and owner files of gone sessions.
func removeDebris() {
	root, err := paths.StateDir()
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-debrisAge)
	for _, dir := range coreDirs {
		filepath.WalkDir(filepath.Join(root, dir), func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			name := entry.Name()
			if !temporaryName.MatchString(name) && !strings.HasSuffix(name, ".taken") {
				return nil
			}
			if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
				removeFile(path)
			}
			return nil
		})
	}
	locks := filepath.Join(root, "locks")
	entries, err := os.ReadDir(locks)
	if err != nil {
		return
	}
	for _, entry := range entries {
		id, kind := sessionLockFile(entry.Name())
		if id == "" || sessionPresent(root, id) {
			continue
		}
		if kind == "owner" {
			removeFile(filepath.Join(locks, entry.Name()))
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".lock")
		if lock, ok, err := TryLock(name); err == nil && ok {
			lock.removeSessionFile() // under the lock
			lock.Release()
		}
	}
}

// sessionLockFile recognizes inbox-<id>.lock, watch-<id>.lock and watch-<id>.owner.
func sessionLockFile(name string) (id, kind string) {
	for _, prefix := range []string{"inbox-", "watch-", "codexwake-"} {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		switch {
		case strings.HasSuffix(rest, ".lock"):
			id, kind = strings.TrimSuffix(rest, ".lock"), "lock"
		case prefix == "watch-" && strings.HasSuffix(rest, ".owner"):
			id, kind = strings.TrimSuffix(rest, ".owner"), "owner"
		default:
			return "", ""
		}
		if ValidSessionID(id) {
			return id, kind
		}
	}
	return "", ""
}

func sessionPresent(root, id string) bool {
	if _, ok := Read(id); ok {
		return true
	}
	for _, kind := range []string{inboxDir, claimedDir, subscriptionsDir} {
		if _, err := os.Lstat(filepath.Join(root, kind, id)); err == nil {
			return true
		}
	}
	return false
}

// PruneReceipts settles every non-terminal receipt, deletes unreadable receipts and receipts that
// were already terminal and were created more than 48 h ago, keeps non-terminal receipts however
// old, then calls pruneAttachments (attach.Prune) when it is not nil. A receipt settled by this
// call is deleted by a later one at the earliest.
func PruneReceipts(at int64, pruneAttachments func(now int64, hasReceipt func(id string) bool)) error {
	dir, err := subdir("sent")
	if err != nil {
		return err
	}
	adapters, running := adapterLocks()
	defer func() {
		for _, lock := range adapters {
			lock.Release()
		}
	}()
	for _, name := range listJSON(dir) {
		file := filepath.Join(dir, name)
		var r Receipt
		switch state, _ := readRecordErr(file, &r); state {
		case recordInvalid:
			removeFile(file)
			continue
		case recordError, recordMissing:
			continue
		}
		if !ValidMessageID(r.ID) || r.ID+".json" != name {
			removeFile(file)
			continue
		}
		if !Terminal(r.Status) {
			// A receipt that reaches its terminal state now is kept until the next prune, so its
			// outcome can be seen at least once.
			UpdateReceipt(r.ID, func(next *Receipt) { Settle(next, at, running[channelOf(next.To)]) })
			continue
		}
		if at-r.CreatedAt > receiptRetention.Milliseconds() {
			removeFile(file)
		}
	}
	if pruneAttachments != nil {
		pruneAttachments(at, func(id string) bool {
			_, ok, err := ReadReceipt(id)
			return ok || err != nil // an unreadable receipt may still exist
		})
	}
	return nil
}

// AbandonAll is run when cross-ping is disabled: every inbox is abandoned with reason, and every
// outbox message is settled by what may already have happened to it.
func AbandonAll(reason string) error {
	root, err := paths.StateDir()
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, kind := range []string{inboxDir, claimedDir} {
		for _, id := range sessionDirs(kind) {
			ids[id] = true
		}
	}
	for _, session := range listSessions() {
		ids[session.Session] = true
	}
	var errs []error
	for id := range ids {
		errs = append(errs, WithLock("inbox-"+id, func() error {
			return abandonQueueLocked(sessionQueueDirs(id), ReasonDisabled, reason)
		}))
	}
	for _, channel := range channels {
		o := outboxes[channel]
		errs = append(errs, WithLock(o.lock, func() error {
			var outboxErrs []error
			for _, kind := range []string{o.queue, o.claimed} {
				dir := filepath.Join(root, kind)
				for _, name := range listJSON(dir) {
					outboxErrs = append(outboxErrs, settleAndRemove(filepath.Join(dir, name), func(r *Receipt) {
						switch {
						case r.PostedAt > 0:
							r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonNoAck, "The remote cross-ping did not confirm receipt."
						case r.Posting: // before a file share mark left with it: the post may have happened
							r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonPostInterrupted, postInterrupted
						case r.CompletingFilesAt > 0 && r.To.Remote && r.To.RemoteID == "":
							// a bot may already have the shared files
							r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonPostInterrupted, postInterrupted
						case r.CompletingFilesAt > 0:
							r.Status, r.ReasonCode, r.Reason = Unconfirmed, ReasonDisabled, reason+" The files may already have been shared."
						default:
							r.Status, r.ReasonCode, r.Reason = Undeliverable, ReasonDisabled, reason
						}
					}))
				}
			}
			return errors.Join(outboxErrs...)
		}))
	}
	return errors.Join(errs...)
}
