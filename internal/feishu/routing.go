// The long-connection receiver only stages events. A separate, single consumer owns
// Feishu posting and peer acknowledgements for the current connection.
package feishu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const (
	ackWindow         = 180 * time.Second
	fileAckWindow     = 24 * time.Hour
	interruptedReason = "The adapter stopped during a Feishu post. Check the thread before retrying."
)

// ownPending lists this channel's outbound receipts that still await a post or an ACK.
func ownPending() []core.Receipt {
	var own []core.Receipt
	for _, r := range store.ListReceipts() {
		if r.To.Remote && isFeishu(r.To) && r.Status == store.Pending {
			own = append(own, r)
		}
	}
	return own
}

// recoverPosts settles posts an earlier worker left without a durable outcome.
// The worker holds both lifetime locks, so no earlier attempt can still be writing.
func recoverPosts() error {
	for _, r := range ownPending() {
		if !r.Posting {
			continue
		}
		if _, _, err := core.UpdateReceipt(r.ID, func(current *core.Receipt) { settle(current, time.Now().UnixMilli()) }); err != nil {
			return err
		}
	}
	return nil
}

// settle applies store.Settle with this adapter's wording for an interrupted post.
func settle(r *core.Receipt, at int64) {
	store.Settle(r, at, false)
	if r.Status == store.Unconfirmed && r.ReasonCode == store.ReasonPostInterrupted {
		r.Reason = interruptedReason
	}
}

func (a *adapter) routeText(ctx context.Context) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	a.retries.Resume(time.Now())
	var retryAt, nextPrune, nextRepair time.Time
	// A reconnect must still respect a throttle recorded on an outstanding post.
	for _, r := range ownPending() {
		if r.RetryAt > 0 {
			if until := time.UnixMilli(r.RetryAt); until.After(retryAt) {
				retryAt = until
			}
		}
	}
	for ctx.Err() == nil {
		now := time.Now()
		if enabled(a.home) && !now.Before(retryAt) {
			if a.repairThreads && !now.Before(nextRepair) {
				a.repairThreads = restoreThreads(a.state, now) != nil
				nextRepair = now.Add(time.Minute)
			}
			if !now.Before(nextPrune) {
				pruneThreads(a.state, now)
				pruneDecisions(a.state, now)
				pruneUploads(a.state, now)
				a.settleAcks(now)
				nextPrune = now.Add(time.Minute)
			}
			delay := a.drainEvents(ctx, now)
			if delay == 0 {
				delay = a.drainOutbox(ctx, now)
			}
			retryAt = time.Now().Add(delay)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// settleAcks ends posts whose peer ACK did not arrive in time.
func (a *adapter) settleAcks(now time.Time) {
	for _, r := range ownPending() {
		if r.PostedAt > 0 && r.AckBy > 0 && now.UnixMilli() >= r.AckBy {
			_, _, _ = core.UpdateReceipt(r.ID, func(r *core.Receipt) { store.Settle(r, now.UnixMilli(), true) })
		}
	}
}

func (a *adapter) drainOutbox(ctx context.Context, now time.Time) time.Duration {
	messages, err := a.outbox()
	if err != nil {
		return 0
	}
	for _, m := range messages {
		if ctx.Err() != nil || !enabled(a.home) {
			break
		}
		if !m.To.Remote || !isFeishu(m.To) {
			continue
		}
		if delay := a.publishMessage(ctx, m, now); delay > 0 {
			return delay
		}
	}
	return 0
}

const filesMayBeShared = " The files may already be in the group."

// failPost ends a message that was not delivered. If its files were or may have been posted, only
// "unconfirmed" is true: "undeliverable" would invite a second copy.
func failPost(id, code, reason string) {
	_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) {
		r.Status, r.ReasonCode, r.Reason = store.Undeliverable, code, reason
		if r.CompletingFilesAt != 0 {
			r.Status, r.Reason = store.Unconfirmed, reason+filesMayBeShared
		}
		r.Posting = false
	})
}

func tooOld(r core.Receipt, now time.Time) bool {
	return now.Sub(time.UnixMilli(r.CreatedAt)) >= 24*time.Hour
}

// expire ends a message that could not be posted within its lifetime.
func expire(r *core.Receipt) {
	r.Status = store.Expired
	if r.CompletingFilesAt != 0 {
		r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, interruptedReason+filesMayBeShared
	}
}

func (a *adapter) publishMessage(ctx context.Context, m core.Message, now time.Time) time.Duration {
	r, ok, err := store.ReadReceipt(m.ID)
	if err != nil || !ok || r.Status != store.Pending || r.PostedAt != 0 {
		return 0
	}
	if r.Posting {
		// A prior attempt reached its write boundary without a durable outcome.
		_, _, _ = core.UpdateReceipt(m.ID, func(r *core.Receipt) { settle(r, now.UnixMilli()) })
		return 0
	}
	if tooOld(r, now) { // checked before anything that may wait, such as an unknown roster
		_, _, _ = core.UpdateReceipt(m.ID, expire)
		return 0
	}
	if r.RetryAt > now.UnixMilli() {
		return 0
	}
	if !a.trusted(m.To.PeerKey) {
		failPost(m.ID, store.ReasonRemoteOffline, "The remote session is offline.")
		return 0
	}
	if len(m.Attachments) > 0 && !m.To.AcceptsAttachments {
		failPost(m.ID, store.ReasonAttachmentRejected, "Update the remote cross-ping before sending attachments.")
		return 0
	}
	if m.To.Thread == "" {
		remote, known := a.roster(m.To.PeerKey)
		if !known {
			return 0 // wait for the peer's first roster
		}
		found := false
		for _, s := range remote.sessions {
			found = found || s.ID == m.To.RemoteID
		}
		if !found {
			failPost(m.ID, store.ReasonRemoteOffline, "The remote session is offline.")
			return 0
		}
	}
	from := Advertisement{ID: digest(m.From.Session), Name: m.From.Name, Provider: m.From.Provider, NoticeName: m.From.NoticeName, Attachments: attach.Supported}
	if from.NoticeName == "" {
		if sender, ok := store.Read(m.From.Session); ok {
			from.NoticeName = sender.Notice()
		} else {
			from.NoticeName = store.NoticeFallback(m.From.Session, m.From.Name, m.From.NameSource, "")
		}
	}
	packet := Packet{Type: "message", ID: m.ID, To: m.To.RemoteID, From: &from, Body: &m.Body, Summary: m.Summary}
	root := m.To.Thread
	if len(m.Attachments) > 0 {
		files, delay, ok := a.sendFiles(ctx, m, now)
		if !ok {
			return delay
		}
		packet.Type, packet.Files = "message-files", files
		if root == "" {
			root = files[0].MessageID // a new conversation starts at its first file
		}
	}
	title := a.config.Host + "/" + m.From.Name + " → " + m.To.Host + "/" + m.To.Name
	message, err := EncodeMessage(peerOpenID(m.To.PeerKey), title, packet)
	if err != nil {
		failPost(m.ID, store.ReasonTooLarge, err.Error())
		return 0
	}
	return a.postOutbox(ctx, m.ID, root, message, len(packet.Files) > 0)
}

func peerOpenID(key string) string { return key[strings.LastIndex(key, "/")+1:] }

// postOutbox commits the write intent before HTTP and checkpoints the result afterwards.
// A terminal or missing receipt vetoes the attempt.
// A file batch gets the longer peer ACK window; a new file conversation has no binding yet.
func (a *adapter) postOutbox(ctx context.Context, id, root string, message outgoing, files bool) time.Duration {
	if ctx.Err() != nil || !enabled(a.home) {
		return 0
	}
	r, applied, err := core.UpdateReceipt(id, func(r *core.Receipt) {
		if r.Status != store.Pending || r.PostedAt != 0 || r.Posting {
			return
		}
		if tooOld(*r, time.Now()) {
			expire(r)
			return
		}
		r.Posting = true
	})
	if err != nil || !applied || r.Status != store.Pending || !r.Posting {
		return 0
	}
	if r.To.Thread != "" || root != "" && !files {
		b, bindErr := lookupOwner(a.state, r.To.PeerKey, root, time.Now())
		if bindErr != nil && !errors.Is(bindErr, errThreadNotOwned) {
			// No HTTP request has started. Retry a transient read on the next pass.
			_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { r.Posting = false })
			return 0
		}
		local, live := store.Read(r.From.Session)
		if bindErr != nil || r.To.Thread != root || !b.owns(r.From.Session, r.To.PeerKey, r.To.RemoteID) ||
			!a.trusted(r.To.PeerKey) || !live || !store.Live(local) {
			failPost(id, store.ReasonThreadNotOwned, errThreadNotOwned.Error())
			return 0
		}
	}
	if ctx.Err() != nil || !enabled(a.home) {
		_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { r.Posting = false })
		return 0
	}
	sent, err := a.client.Send(ctx, a.config.ChatID, root, message, id)
	done := time.Now()
	var api *APIError
	var delay time.Duration
	current, recorded, recordErr := core.UpdateReceipt(id, func(r *core.Receipt) {
		r.Posting = false
		switch {
		case err == nil:
			thread := root
			if thread == "" {
				thread = sent.MessageID
			}
			r.Transport = &store.Transport{Kind: transportBridge, Thread: thread}
			r.RetryAt = 0
			r.PostedAt = done.UnixMilli()
			r.CompletingFilesAt = 0
			r.AckBy = done.Add(ackWindow).UnixMilli()
			if files {
				r.AckBy = done.Add(fileAckWindow).UnixMilli()
			}
		case errors.Is(err, ErrAmbiguous):
			r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, interruptedReason
		case errors.As(err, &api) && api.RetryAfter == 0 && (api.Code != 0 || api.Status < 500):
			r.Status, r.ReasonCode, r.Reason = store.Undeliverable, store.ReasonFeishuError, api.Error()
			if files {
				r.Status, r.Reason = store.Unconfirmed, api.Error()+"."+filesMayBeShared
			}
		default:
			delay = time.Second
			if api != nil {
				delay = max(delay, api.RetryAfter)
			}
			r.RetryAt = done.Add(delay).UnixMilli()
		}
	})
	if err == nil && recorded && recordErr == nil {
		owner, p, at := receiptThread(current)
		if bindErr := rememberThread(a.state, owner, p, at); bindErr != nil {
			a.repairThreads = true
		}
	}
	return delay
}

func (a *adapter) drainEvents(ctx context.Context, now time.Time) time.Duration {
	dir := filepath.Join(a.state, "feishu-events")
	files, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	for _, file := range files {
		if ctx.Err() != nil || !enabled(a.home) {
			return 0
		}
		name, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !strings.HasPrefix(name, "s") || !store.ValidMessageID(name) || !file.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, file.Name())
		var item stagedEvent
		if err := readJSON(path, &item); err != nil {
			continue
		}
		key, err := stagedID(item.Peer, item.EventID)
		if err != nil || key != name {
			continue
		}
		if now.UnixMilli()-item.At >= (24 * time.Hour).Milliseconds() {
			_ = os.Remove(path)
			continue
		}
		if !a.retries.Due(name, now) {
			continue
		}
		done, delay := a.handleEvent(ctx, name, item, now)
		if done {
			_ = os.Remove(path)
			a.retries.Done(name)
		}
		if delay > 0 {
			return delay
		}
	}
	return 0
}

// handleEvent reports whether the staged event name is finished. Its delay stops the whole queue
// and is set only when Feishu throttles this app; other failures postpone this event alone.
func (a *adapter) handleEvent(ctx context.Context, name string, item stagedEvent, now time.Time) (bool, time.Duration) {
	if !a.trusted(item.Peer) {
		return true, 0
	}
	packet := item.Message.Packet
	if packet.Type == "altered" {
		return a.refuseAltered(ctx, name, item)
	}
	if !packet.valid() || packet.Type == "roster" {
		return true, 0
	}
	if packet.Type == "ack" {
		return a.applyAck(item, packet), 0
	}
	parts := strings.Split(item.Peer, "/")
	peer, _ := a.peerFor(parts[4])
	r, ok := a.roster(item.Peer)
	if ok {
		peer = r.peer
	} else {
		// A reply to an established conversation may arrive before this connection's
		// first roster. The endpoint is still trusted by the configuration.
		b, err := lookupOwner(a.state, item.Peer, item.Message.Root, now)
		if err != nil && !errors.Is(err, errThreadNotOwned) {
			return false, 0
		}
		if err != nil {
			return item.RegisteredBy > 0 && now.UnixMilli() >= item.RegisteredBy, 0
		}
		if peer.Host == "" {
			peer.Host = b.Remote.Host
		}
	}
	if peer.Host == "" {
		return false, 0 // no roster or binding names this peer yet
	}
	id, err := InboundID(item.Peer, packet.ID)
	if err != nil {
		return true, 0
	}
	decision, err := a.incomingResult(ctx, item, peer, packet, id)
	if err != nil {
		var retry fileRetry
		if !errors.As(err, &retry) || ctx.Err() != nil {
			return false, 0 // an interrupted attempt is not a failed one
		}
		if retry.throttle {
			return false, retry.delay
		}
		if !a.retries.Failed(name, time.Now()) {
			return false, 0
		}
		decision = peerDecision{Result: "refused", FromID: packet.From.ID, To: packet.To, Root: item.Message.Root, FileError: "file_transfer_failed"}
		if a.saveDecision(id, decision) != nil {
			return false, 0
		}
	}
	return a.confirm(ctx, name, item, decision)
}

// refuseAltered answers a message whose text Feishu changed. Delivering it would pass off
// other words as the sender's. The decision is kept, so a later copy gets the same answer.
func (a *adapter) refuseAltered(ctx context.Context, name string, item stagedEvent) (bool, time.Duration) {
	id, err := InboundID(item.Peer, item.Message.Packet.ID)
	if err != nil {
		return true, 0
	}
	path := filepath.Join(a.state, "feishu-decisions", id+".json")
	var decision peerDecision
	if err := readJSON(path, &decision); errors.Is(err, os.ErrNotExist) {
		decision = peerDecision{Result: "refused", Root: item.Message.Root, FileError: "content_mismatch"}
		if a.saveDecision(id, decision) != nil {
			return false, 0
		}
	} else if err != nil {
		return false, 0
	}
	return a.confirm(ctx, name, item, decision)
}

func (a *adapter) saveDecision(id string, decision peerDecision) error {
	dir := filepath.Join(a.state, "feishu-decisions")
	if err := paths.Prepare(dir); err != nil {
		return err
	}
	return store.WriteJSON(filepath.Join(dir, id+".json"), decision)
}

// confirm posts the decision under the message it answers.
func (a *adapter) confirm(ctx context.Context, name string, item stagedEvent, decision peerDecision) (bool, time.Duration) {
	id := item.Message.Packet.ID
	ack, err := EncodeAck(peerOpenID(item.Peer), Packet{Type: "ack", ID: id, Result: decision.Result, FileError: decision.FileError})
	if err != nil || ctx.Err() != nil || !enabled(a.home) {
		return false, 0
	}
	_, err = a.client.Send(ctx, a.config.ChatID, item.Message.thread(), ack, "ack-"+id)
	if err == nil {
		return true, 0
	}
	var api *APIError
	if errors.As(err, &api) && api.RetryAfter > 0 {
		return false, api.RetryAfter
	}
	if errors.As(err, &api) && api.Code != 0 && !tokenCodes[api.Code] {
		return true, 0
	}
	if ctx.Err() != nil {
		return false, 0
	}
	a.retries.Failed(name, time.Now()) // the decision is saved, so keep trying until the event expires
	return false, 0
}

func (a *adapter) applyAck(item stagedEvent, p Packet) bool {
	r, ok, err := store.ReadReceipt(p.ID)
	if err != nil {
		return false
	}
	if !ok || r.Status != store.Pending || r.To.PeerKey != item.Peer || item.Message.Root == "" {
		return true
	}
	if r.PostedAt == 0 {
		return !r.Posting // keep a plausible early ACK until the post is checkpointed
	}
	if r.Transport == nil || r.Transport.Kind != transportBridge || r.Transport.Thread != item.Message.Root {
		return true
	}
	_, _, err = core.UpdateReceipt(p.ID, func(r *core.Receipt) {
		store.Settle(r, time.Now().UnixMilli(), true)
		if r.Status != store.Pending {
			return
		}
		switch p.Result {
		case "accepted":
			r.Status = store.Accepted
		case "offline":
			r.Status, r.ReasonCode, r.Reason = store.Undeliverable, store.ReasonRemoteOffline, "The remote session is offline."
		case "refused":
			r.Status, r.ReasonCode, r.Reason = store.Undeliverable, store.ReasonRemoteRefused, "The remote cross-ping refused delivery."
			if p.FileError != "" {
				r.Reason += " (" + p.FileError + ")"
			}
		}
	})
	return err == nil
}

// peerDecision is the transport answer to one wire message. Later local pickup, expiry
// or the recipient leaving must not change the answer to a replay of the same wire ID.
type peerDecision struct {
	Result    string `json:"result"`
	FromID    string `json:"fromId"`
	To        string `json:"to"`
	Root      string `json:"root,omitempty"`
	FileError string `json:"file_error,omitempty"`
}

func (a *adapter) incomingResult(ctx context.Context, item stagedEvent, peer Peer, p Packet, id string) (peerDecision, error) {
	path := filepath.Join(a.state, "feishu-decisions", id+".json")
	decision := peerDecision{FromID: p.From.ID, To: p.To, Root: item.Message.Root}
	var prior peerDecision
	if err := readJSON(path, &prior); err == nil {
		if prior.FromID != decision.FromID || prior.To != decision.To || prior.Root != decision.Root {
			decision.Result = "refused"
			return decision, nil
		}
		return prior, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return peerDecision{}, err
	}
	result, err := a.acceptMessage(ctx, item, peer, p, id)
	var problem fileProblem
	if errors.As(err, &problem) {
		result, decision.FileError, err = "refused", string(problem), nil
	}
	if err != nil {
		return peerDecision{}, err
	}
	decision.Result = result
	return decision, a.saveDecision(id, decision)
}

func localOutcome(r core.Receipt) string {
	if r.Status == store.Pending || r.Status == store.Delivered {
		return "accepted"
	}
	if r.ReasonCode == store.ReasonTargetOffline || r.ReasonCode == store.ReasonTargetEnded {
		return "offline"
	}
	return "refused"
}

func (a *adapter) acceptMessage(ctx context.Context, item stagedEvent, peer Peer, p Packet, id string) (string, error) {
	m := item.Message
	// Recover a crash after durable core intake but before recording the ACK.
	r, ok, err := store.ReadReceipt(id)
	if err != nil {
		return "", err
	}
	if ok {
		if r.From.PeerKey != item.Peer || r.From.RemoteID != p.From.ID || digest(r.To.Session) != p.To || m.Root != "" && r.From.Thread != m.Root {
			return "refused", nil
		}
		if r.Status != store.Queued {
			result := localOutcome(r)
			if result == "accepted" {
				owner, remote, at := receiptThread(r)
				return result, rememberThread(a.state, owner, remote, at)
			}
			return result, nil
		}
	}
	if m.Root == "" && !time.UnixMilli(m.Created).After(time.Now().Add(-threadLifetime)) {
		return "offline", nil // a replayed, long-expired top-level message
	}
	set, err := readThreads(a.state, m.thread())
	if err != nil {
		return "", err
	}
	b, bound := set[item.Peer]
	if m.Root != "" && (!bound || !b.active(time.Now())) {
		b, err = lookupOwner(a.state, item.Peer, m.Root, time.Now())
		switch {
		case errors.Is(err, errThreadNotOwned) && !bound && p.Type == "message-files" && p.Files[0].MessageID == m.Root &&
			time.UnixMilli(m.Created).After(time.Now().Add(-threadLifetime)):
			// A new file conversation starts at its own first file message.
		case errors.Is(err, errThreadNotOwned):
			return "offline", nil
		case err != nil:
			return "", err
		default:
			bound = true
		}
	}
	if bound && (digest(b.Owner) != p.To || !b.owns(b.Owner, item.Peer, p.From.ID)) {
		return "offline", nil
	}
	sessions, err := a.online()
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if digest(s.Session) != p.To || bound && s.Session != b.Owner {
			continue
		}
		from := remoteParty(item.Peer, peer.Host, *p.From)
		from.Thread = m.thread()
		var files []string
		if p.Type == "message-files" {
			if files, err = a.downloadFiles(ctx, item, p.Files, id); err != nil {
				return "", err
			}
		}
		r, err := core.Send(core.SendRequest{ReceivedID: id, From: from, To: core.LocalParty(s), Body: *p.Body, Summary: p.Summary, Attachments: files})
		if errors.Is(err, core.ErrSendLimit) {
			attach.DiscardDownloads(item.Day, id)
			return "refused", nil
		}
		if err != nil {
			return "", err
		}
		result := localOutcome(r)
		if result == "accepted" {
			return result, rememberThread(a.state, s.Session, from, time.Now().UnixMilli())
		}
		return result, nil
	}
	return "offline", nil
}

func pruneDecisions(state string, now time.Time) {
	dir := filepath.Join(state, "feishu-decisions")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !strings.HasPrefix(id, "s") || !store.ValidMessageID(id) || !f.Type().IsRegular() {
			continue
		}
		info, err := f.Info()
		if err == nil && now.Sub(info.ModTime()) >= 48*time.Hour {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}
