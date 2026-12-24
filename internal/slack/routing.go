// The socket receiver only stages events. A separate, single consumer owns
// Slack posting and peer acknowledgements for the current connection.
package slack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const (
	filesMayBeShared = " The files may already be in the channel."
	expiredShare     = "The message that hands over the files could not be posted in time." + filesMayBeShared
)

func recoverPosts() error {
	// The worker holds both lifetime locks. No earlier attempt can still be writing.
	for _, r := range store.ListReceipts() {
		if !r.To.Remote || feishuParty(r.To) || r.Status != store.Pending || !r.Posting {
			continue
		}
		if _, _, err := core.UpdateReceipt(r.ID, func(current *core.Receipt) { store.Settle(current, time.Now().UnixMilli(), false) }); err != nil {
			return err
		}
	}
	return nil
}

// feishuParty marks a recipient of the Feishu adapter, which settles its own posts.
func feishuParty(p core.Party) bool { return p.Channel == store.ChannelFeishu }

func (a *adapter) roster(key string) (peerRoster, bool) {
	a.book.mu.Lock()
	defer a.book.mu.Unlock()
	r, ok := a.book.peers[key]
	return r, ok
}

func (a *adapter) routeText(ctx context.Context) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	a.retries.Resume(time.Now())
	var retryAt, nextPrune, nextRepair, nextUploadSweep time.Time
	// A reconnect must still respect a throttle recorded on an outstanding post.
	for _, r := range store.ListReceipts() {
		if r.To.Remote && !feishuParty(r.To) && r.Status == store.Pending && r.RetryAt > 0 {
			if until := time.UnixMilli(r.RetryAt); until.After(retryAt) {
				retryAt = until
			}
		}
	}
	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(nextUploadSweep) {
			// Neither Retry-After nor a batch's own pause extends the local reconciliation deadline.
			a.sweepUploads(now)
			nextUploadSweep = now.Add(time.Second)
		}
		if enabled(a.home) && !now.Before(retryAt) {
			if a.repairThreads && !now.Before(nextRepair) {
				a.repairThreads = restoreThreads(a.state, now) != nil
				nextRepair = now.Add(time.Minute)
			}
			if !now.Before(nextPrune) {
				pruneThreads(a.state, now)
				pruneDecisions(a.state, now)
				nextPrune = now.Add(time.Hour)
			}
			stagedDelay := a.drainEvents(ctx, now)
			if stagedDelay > 0 {
				retryAt = time.Now().Add(stagedDelay)
			} else {
				retryAt = time.Now().Add(a.drainOutbox(ctx, now))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *adapter) drainOutbox(ctx context.Context, now time.Time) time.Duration {
	claim, messages, err := store.ClaimOutbox()
	if err != nil || claim == nil {
		return 0
	}
	claim.Abort() // keep pending work; never hold the queue lock over HTTP
	for _, m := range messages {
		if ctx.Err() != nil || !enabled(a.home) {
			break
		}
		if delay := a.publishMessage(ctx, m, now); delay > 0 {
			return delay
		}
	}
	return 0
}

// failPost ends a message that was not delivered. If its files were or may have been shared, only
// "unconfirmed" is true: "undeliverable" would invite a second copy.
func failPost(id, code, reason string) {
	_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) {
		r.Status, r.ReasonCode, r.Reason = store.Undeliverable, code, reason
		if r.CompletingFilesAt != 0 {
			r.Status, r.Reason = store.Unconfirmed, reason+filesMayBeShared
		}
		r.CompletingFilesAt = 0
		r.Posting = false
	})
}

func (a *adapter) publishMessage(ctx context.Context, m core.Message, now time.Time) time.Duration {
	r, ok, err := store.ReadReceipt(m.ID)
	if err != nil || !ok || r.Status != store.Pending || r.PostedAt != 0 || r.RetryAt > now.UnixMilli() || !a.retries.Due(m.ID, now) {
		return 0
	}
	if r.Posting {
		// A prior attempt reached its write boundary without a durable outcome.
		_, _, _ = core.UpdateReceipt(m.ID, func(r *core.Receipt) { store.Settle(r, now.UnixMilli(), false) })
		return 0
	}
	if r.CompletingFilesAt != 0 {
		b, e := a.batchFor(m, r)
		if e != nil || b.Parent == "" || m.To.RemoteID == "" {
			return a.reconcileShare(ctx, m, r)
		}
		// Already verified: do not issue a second completion. The addressed
		// wire post must still pass its own recipient and lifetime checks.
		if now.Sub(time.UnixMilli(r.CreatedAt)) >= 24*time.Hour {
			_, _, _ = core.UpdateReceipt(m.ID, func(r *core.Receipt) {
				r.CompletingFilesAt = 0
				r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, expiredShare
			})
			return 0
		}
	}
	var p Peer
	remote, known := a.roster(m.To.PeerKey)
	if m.To.Thread != "" {
		p, known = a.threadPeer(m.To.PeerKey)
		if !known || p.Bridge != (m.To.RemoteID != "") {
			failPost(m.ID, store.ReasonRemoteOffline, "The remote session is offline.")
			return 0
		}
	} else {
		if !known {
			// Wait for discovery after reconnect.
			return 0
		}
		p = remote.peer
	}
	display := m.From.Name + " → " + m.To.Name + "\n" + m.Body
	post := Post{Channel: p.Channel, ThreadTS: m.To.Thread, Blocks: PlainTextBlocks(display)}
	if p.Bridge && m.To.Thread == "" {
		if remote.expires <= now.UnixMilli() {
			return 0
		}
		found := false
		for _, s := range remote.sessions {
			if s.ID == m.To.RemoteID {
				if len(m.Attachments) > 0 && !s.Attachments {
					failPost(m.ID, store.ReasonAttachmentRejected, "Update the remote cross-ping before sending attachments.")
					return 0
				}
				found = true
				break
			}
		}
		if !found {
			failPost(m.ID, store.ReasonRemoteOffline, "The remote session is offline.")
			return 0
		}
	}
	var batch uploadBatch
	if len(m.Attachments) > 0 {
		if !m.To.AcceptsAttachments {
			failPost(m.ID, store.ReasonAttachmentRejected, "Update the remote cross-ping before sending attachments.")
			return 0
		}
		batch, err = a.batchFor(m, r)
		if err != nil {
			return a.fileDelay(ctx, m.ID, err)
		}
		if err = a.uploadSnapshots(ctx, m, p, &batch); err != nil {
			return a.fileDelay(ctx, m.ID, err)
		}
	}
	if p.Bridge {
		from := Advertisement{ID: digest(m.From.Session), Name: m.From.Name, Provider: m.From.Provider, Status: "idle", NoticeName: m.From.NoticeName, Attachments: attach.Supported}
		if from.NoticeName == "" {
			if sender, ok := store.Read(m.From.Session); ok {
				from.NoticeName = sender.Notice()
			} else {
				from.NoticeName = store.NoticeFallback(m.From.Session, m.From.Name, m.From.NameSource, "")
			}
		}
		packet := Packet{Type: "message", ID: m.ID, To: m.To.RemoteID, From: &from, Body: &m.Body, Summary: m.Summary}
		if len(batch.Files) > 0 {
			packet.Type = "message-files"
			for _, f := range batch.Files {
				packet.Files = append(packet.Files, f.ID)
			}
		}
		post.Text, err = EncodePacket(p.UserID, packet)
		if err != nil {
			failPost(m.ID, store.ReasonTooLarge, err.Error())
			return 0
		}
	} else {
		escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(m.Body)
		post.Text = "<@" + p.UserID + "> [" + core.Address(m.From) + "] " + escaped
	}
	if len(batch.Files) > 0 {
		if batch.Parent == "" {
			comment := post.Text
			if p.Bridge {
				comment = m.From.Name + " → " + m.To.Name
			}
			if err = a.complete(ctx, m, p, batch, comment); err != nil {
				return a.fileDelay(ctx, m.ID, err)
			}
			r, ok, err = store.ReadReceipt(m.ID)
			if err != nil || !ok || r.CompletingFilesAt == 0 {
				return 0
			}
			return a.reconcileShare(ctx, m, r)
		}
		if !p.Bridge {
			return 0
		}
		post.ThreadTS = batch.Parent
		return a.postOutbox(ctx, m.ID, true, post, true)
	}
	return a.postOutboxText(ctx, m.ID, p.Bridge, post)
}

// postOutboxText commits the write intent before HTTP and checkpoints the result
// afterwards. A terminal or missing receipt vetoes the attempt.
func (a *adapter) postOutboxText(ctx context.Context, id string, bridge bool, post Post) time.Duration {
	return a.postOutbox(ctx, id, bridge, post, false)
}
func (a *adapter) postOutbox(ctx context.Context, id string, bridge bool, post Post, files bool) time.Duration {

	if ctx.Err() != nil || !enabled(a.home) {
		return 0
	}
	r, applied, err := core.UpdateReceipt(id, func(r *core.Receipt) {
		if r.Status != store.Pending || r.PostedAt != 0 || r.Posting {
			return
		}
		if time.Since(time.UnixMilli(r.CreatedAt)) >= 24*time.Hour {
			r.Status = store.Expired
			if files {
				r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, expiredShare
			}
			return
		}
		r.Posting = true
	})
	if err != nil || !applied {
		return 0
	}
	// UpdateReceipt can also have applied expiry. Only a stored posting intent authorizes HTTP.
	if r.Status != store.Pending || !r.Posting {
		return 0
	}
	if r.To.Thread != "" || post.ThreadTS != "" && !files {
		b, bindErr := lookupOwner(a.state, r.To.PeerKey, post.ThreadTS, time.Now())
		if bindErr != nil && !errors.Is(bindErr, errThreadNotOwned) {
			// No HTTP request has started. Retry a transient read on the next pass.
			_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { r.Posting = false })
			return 0
		}
		peer, trusted := a.threadPeer(r.To.PeerKey)
		local, live := store.Read(r.From.Session)
		if bindErr != nil || r.To.Thread != post.ThreadTS || !b.owns(r.From.Session, r.To.PeerKey, r.To.RemoteID) ||
			!trusted || peer.Channel != post.Channel || !live || !store.Live(local) {
			failPost(id, store.ReasonThreadNotOwned, errThreadNotOwned.Error())
			return 0
		}
	}
	if ctx.Err() != nil || !enabled(a.home) {
		_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { r.Posting = false })
		return 0
	}
	ts, err := a.client.PostMessage(ctx, post)
	done := time.Now()
	var api *APIError
	var delay time.Duration
	current, recorded, recordErr := core.UpdateReceipt(id, func(r *core.Receipt) {
		r.Posting = false
		switch {
		case err == nil:
			parent := post.ThreadTS
			if parent == "" {
				parent = ts
			}
			r.Transport = &store.Transport{Kind: store.TransportSlack, Thread: parent}
			r.RetryAt = 0
			if bridge {
				r.Transport.Kind = store.TransportSlackBridge
				r.PostedAt = done.UnixMilli()
				window := 180 * time.Second
				if files {
					window = 24 * time.Hour
				}
				r.AckBy = done.Add(window).UnixMilli()
			} else {
				r.Status = store.Posted
			}
		case errors.Is(err, ErrAmbiguous):
			r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, "The adapter stopped during a Slack post. Check the thread before retrying."
		case errors.As(err, &api) && api.RetryAfter == 0:
			r.Status, r.ReasonCode, r.Reason = store.Undeliverable, store.ReasonSlackError, api.Code
			if files {
				r.Status, r.Reason = store.Unconfirmed, api.Code+"."+filesMayBeShared
			}
		default:
			delay = time.Second
			if api != nil {
				delay = max(delay, api.RetryAfter)
			}
			r.RetryAt = done.Add(delay).UnixMilli()
		}
		if r.PostedAt != 0 || store.Terminal(r.Status) {
			r.CompletingFilesAt = 0 // until then, only this mark tells that the files are in the channel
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
	dir := filepath.Join(a.state, "slack-events")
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
		key, err := InboundID(item.Peer, item.EventID)
		if err != nil || key != name {
			continue
		}
		if now.UnixMilli()-item.At >= int64(24*time.Hour/time.Millisecond) {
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
// and is set only when Slack throttles this app; other failures postpone this event alone.
func (a *adapter) handleEvent(ctx context.Context, name string, item stagedEvent, now time.Time) (bool, time.Duration) {
	e := item.Event
	author, trusted := a.peer(e, false, true)
	if !trusted {
		return true, 0
	}
	key, err := PeerKey(a.identity.TeamID, a.identity.BotID, author.Channel, author.BotID, author.UserID)
	if err != nil || key != item.Peer {
		return true, 0
	}
	packet, err := DecodePacket(a.identity.UserID, e.Text)
	if err == nil && packet.Type == "ack" {
		if !author.Bridge {
			return true, 0
		}
		return a.applyAck(item, packet), 0
	}
	r, ok := a.roster(item.Peer)
	if !ok || r.peer.Bridge && r.expires <= now.UnixMilli() {
		// A reply to an established conversation may arrive before this
		// connection's first roster. The current endpoint must still be trusted.
		p := author
		b, err := lookupOwner(a.state, item.Peer, e.Thread, now)
		if err != nil && !errors.Is(err, errThreadNotOwned) {
			return false, 0
		}
		if err != nil || p.Bridge != (b.Remote.RemoteID != "") {
			return item.RegisteredBy > 0 && now.UnixMilli() >= item.RegisteredBy, 0
		}
		if p.Name == "" {
			p.Name = b.Remote.Host
		}
		r.peer = p
	}
	if !r.peer.Bridge {
		return a.receiveBot(ctx, name, item, r.peer)
	}
	if err != nil || packet.Type != "message" && packet.Type != "message-files" {
		return true, 0
	}
	id, err := InboundID(item.Peer, packet.ID)
	if err != nil {
		return true, 0
	}
	thread := e.Thread
	if thread == "" {
		thread = e.TS
	}
	decision, err := a.incomingResult(ctx, item, r.peer, packet, id, thread)
	if err != nil {
		var retry fileRetry
		if !errors.As(err, &retry) {
			return false, 0
		}
		if retry.throttle {
			return false, retry.delay
		}
		if !a.postpone(ctx, name, retry) {
			return false, 0
		}
		decision = peerDecision{Result: "refused", FromID: packet.From.ID, To: packet.To, Thread: e.Thread, FileError: "file_transfer_failed"}
		if a.saveDecision(id, decision) != nil {
			return false, 0
		}
	}
	result := decision.Result
	ack := Packet{Type: "ack", ID: packet.ID, Result: result, FileError: decision.FileError}
	text, err := EncodePacket(r.peer.UserID, ack)
	if err != nil || ctx.Err() != nil || !enabled(a.home) {
		return false, 0
	}
	_, err = a.client.PostMessage(ctx, Post{Channel: r.peer.Channel, ThreadTS: thread, Text: text, Blocks: PlainTextBlocks("cross-ping · " + packet.ID + " · " + result)})
	if err == nil {
		return true, 0
	}
	var api *APIError
	if errors.As(err, &api) && api.RetryAfter > 0 {
		return false, api.RetryAfter
	}
	if errors.As(err, &api) && api.Status < 500 {
		return true, 0
	}
	if ctx.Err() != nil {
		return false, 0
	}
	a.retries.Failed(name, time.Now()) // the decision is saved, so keep trying until the event expires
	return false, 0
}

// postpone makes one event wait after a file problem. It reports true when the event has kept
// failing for too long.
func (a *adapter) postpone(ctx context.Context, name string, retry fileRetry) (giveUp bool) {
	if ctx.Err() != nil {
		return false // interrupted, which says nothing about the file
	}
	if retry.waiting {
		a.retries.Wait(name, time.Now(), retry.delay)
		return false
	}
	return a.retries.Failed(name, time.Now())
}

func (a *adapter) saveDecision(id string, decision peerDecision) error {
	dir := filepath.Join(a.state, "slack-decisions")
	if err := paths.Prepare(dir); err != nil {
		return err
	}
	return store.WriteJSON(filepath.Join(dir, id+".json"), decision)
}

func (a *adapter) applyAck(item stagedEvent, p Packet) bool {
	r, ok, err := store.ReadReceipt(p.ID)
	if err != nil {
		return false
	}
	if !ok || r.Status != store.Pending || r.To.PeerKey != item.Peer || item.Event.Thread == "" {
		return true
	}
	if r.PostedAt == 0 {
		return !r.Posting
	}
	if r.Transport == nil || r.Transport.Kind != store.TransportSlackBridge || r.Transport.Thread != item.Event.Thread {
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

// The peer ACK is a transport decision. Later local pickup, expiry, or the
// recipient leaving must not change the answer to a replay of the same wire ID.
type peerDecision struct {
	Result    string `json:"result"`
	FromID    string `json:"fromId"`
	To        string `json:"to"`
	Thread    string `json:"thread,omitempty"`
	FileError string `json:"file_error,omitempty"`
}

func (a *adapter) incomingResult(ctx context.Context, item stagedEvent, peer Peer, p Packet, id, thread string) (peerDecision, error) {
	path := filepath.Join(a.state, "slack-decisions", id+".json")
	decision := peerDecision{FromID: p.From.ID, To: p.To, Thread: item.Event.Thread}
	var prior peerDecision
	if err := readJSON(path, &prior); err == nil {
		if prior.FromID != decision.FromID || prior.To != decision.To || prior.Thread != decision.Thread {
			decision.Result = "refused"
			return decision, nil
		}
		return prior, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return peerDecision{}, err
	}
	result, err := a.acceptMessage(ctx, item, peer, p, id, thread)
	if err != nil {
		var problem fileProblem
		if !errors.As(err, &problem) {
			return peerDecision{}, err
		}
		decision.FileError = string(problem)
		result = "refused"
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

func (a *adapter) acceptMessage(ctx context.Context, item stagedEvent, peer Peer, p Packet, id, thread string) (string, error) {
	// Recover a crash after durable core intake but before recording the ACK.
	r, ok, err := store.ReadReceipt(id)
	if err != nil {
		return "", err
	}
	if ok {
		if r.From.PeerKey != item.Peer || r.From.RemoteID != p.From.ID || digest(r.To.Session) != p.To || item.Event.Thread != "" && r.From.Thread != item.Event.Thread {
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
	if item.Event.Thread == "" && item.Event.TS != "" && oldRoot(item.Event.TS, time.Now()) {
		return "offline", nil
	}
	if p.Type == "message-files" && item.Event.Thread == "" {
		return "", fileProblem("file_share_not_visible")
	}
	fileRoot := false
	set, err := readThreads(a.state, thread)
	if err != nil {
		return "", err
	}
	b, bound := set[item.Peer]
	if item.Event.Thread != "" && (!bound || !b.active(time.Now())) {
		b, err = lookupOwner(a.state, item.Peer, thread, time.Now())
		if errors.Is(err, errThreadNotOwned) {
			if p.Type != "message-files" || bound || oldRoot(thread, time.Now()) {
				return "offline", nil
			}
			fileRoot = true
		} else if err != nil {
			return "", err
		} else {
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
		from := entryFor(item.Peer, peer.Name, *p.From, 0).Party
		from.Thread = thread
		var files []string
		if p.Type == "message-files" {
			files, err = a.downloadFiles(ctx, item, peer, p.Files, id, thread, fileRoot || item.Event.Thread == "")
			if err != nil {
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
	dir := filepath.Join(state, "slack-decisions")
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

var botCommand = regexp.MustCompile(`(?s)^(?:to|发给)\s+([a-z0-9][a-z0-9._-]{0,39}(?: \[[0-9a-f]{6}\])?)(?:\s+(.+))?$`)

func (a *adapter) receiveBot(ctx context.Context, name string, item stagedEvent, peer Peer) (bool, time.Duration) {
	e := item.Event
	id, err := InboundID(item.Peer, item.EventID)
	if err != nil {
		return true, 0
	}
	prior, exists, err := store.ReadReceipt(id)
	if err != nil {
		return false, 0
	}
	if exists && prior.Status != store.Queued {
		if localOutcome(prior) != "accepted" {
			return true, 0
		}
		owner, p, at := receiptThread(prior)
		return rememberThread(a.state, owner, p, at) == nil, 0
	}

	mention := "<@" + a.identity.UserID + ">"
	text := e.Text
	parent := e.Thread
	var to core.Party
	if parent != "" {
		b, err := lookupOwner(a.state, item.Peer, parent, time.Now())
		if err != nil {
			return errors.Is(err, errThreadNotOwned), 0
		}
		local, ok := store.Read(b.Owner)
		if !ok || !store.Live(local) || b.Remote.RemoteID != "" {
			return true, 0
		}
		to = core.LocalParty(local)
		text = strings.TrimSpace(strings.TrimPrefix(text, mention))
	} else {
		parent = e.TS
		if oldRoot(parent, time.Now()) {
			return true, 0
		}
		command, ok := strings.CutPrefix(text, mention)
		if !ok {
			return true, 0
		}
		match := botCommand.FindStringSubmatch(strings.TrimSpace(command))
		if match == nil {
			return true, 0
		}
		locals, err := a.online()
		if err != nil {
			return false, 0
		}
		if exists {
			to = prior.To
		} else {
			to, err = core.ResolveTarget(match[1], locals, nil)
			if err != nil {
				return true, 0
			}
		}
		text = match[2]
		set, err := readThreads(a.state, parent)
		if err != nil {
			return false, 0
		}
		if b, ok := set[item.Peer]; ok && !b.owns(to.Session, item.Peer, "") {
			return true, 0
		}
	}
	if to.Provider == proc.ProviderChatGPT || (strings.TrimSpace(text) == "" && len(e.Files) == 0) || len(text) > 16*1024 {
		return true, 0
	}
	from := botEntry(item.Peer, peer.Name).Party
	from.Thread = parent
	body := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text)
	var files []string
	if len(e.Files) > 0 {
		var ids []string
		for _, ref := range e.Files {
			ids = append(ids, ref.ID)
		}
		files, err = a.downloadFiles(ctx, item, peer, ids, id, parent, e.Thread == "")
		if err != nil {
			var retry fileRetry
			if errors.As(err, &retry) {
				if retry.throttle {
					return false, retry.delay
				}
				return a.postpone(ctx, name, retry), 0
			}
			return ctx.Err() == nil, 0
		}
	}
	r, err := core.Send(core.SendRequest{From: from, To: to, Body: body, ReceivedID: id, Attachments: files})
	if errors.Is(err, core.ErrSendLimit) {
		attach.DiscardDownloads(item.Day, id)
		return true, 0
	}
	if err != nil {
		return false, 0
	}
	if localOutcome(r) != "accepted" {
		return true, 0
	}
	return rememberThread(a.state, to.Session, from, time.Now().UnixMilli()) == nil, 0
}
