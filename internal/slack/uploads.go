package slack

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

type uploadFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}
type uploadBatch struct {
	PeerKey string       `json:"peerKey"`
	Thread  string       `json:"requestedThread,omitempty"`
	Files   []uploadFile `json:"files"`
	Parent  string       `json:"verifiedParent,omitempty"`
}

var errPostVeto = errors.New("publication vetoed")

func (a *adapter) uploadPath(id string) string {
	return filepath.Join(a.state, "slack-uploads", id+".json")
}

func (a *adapter) batchFor(m core.Message, r core.Receipt) (uploadBatch, error) {
	var b uploadBatch
	err := readJSON(a.uploadPath(m.ID), &b)
	if errors.Is(err, os.ErrNotExist) && r.CompletingFilesAt == 0 {
		b = uploadBatch{PeerKey: m.To.PeerKey, Thread: m.To.Thread}
	} else if err != nil {
		return b, fileRetry{delay: time.Second}
	}
	if b.PeerKey != m.To.PeerKey || b.Thread != m.To.Thread || len(m.Attachments) == 0 || len(m.Attachments) > attach.MaxFiles || len(b.Files) > len(m.Attachments) ||
		(b.Parent != "" && (!slackTS.MatchString(b.Parent) || b.Thread != "" && b.Parent != b.Thread)) ||
		((r.CompletingFilesAt != 0 || b.Parent != "") && len(b.Files) != len(m.Attachments)) {
		return b, fileProblem("invalid_upload_checkpoint")
	}
	seen := map[string]bool{}
	left := attach.MaxBytes
	for i, f := range b.Files {
		if !fileID.MatchString(f.ID) || seen[f.ID] || f.Name != filepath.Base(m.Attachments[i]) || f.Size < 0 || f.Size > left {
			return b, fileProblem("invalid_upload_checkpoint")
		}
		seen[f.ID] = true
		left -= f.Size
	}
	return b, nil
}

func (a *adapter) saveBatch(id string, b uploadBatch) error {
	if err := paths.Prepare(filepath.Dir(a.uploadPath(id))); err != nil {
		return fileRetry{delay: time.Second}
	}
	if err := store.WriteJSON(a.uploadPath(id), b); err != nil {
		return fileRetry{delay: time.Second}
	}
	return nil
}

func (a *adapter) fileGate(ctx context.Context, m core.Message, p Peer) error {
	if ctx.Err() != nil || !enabled(a.home) {
		return errPostVeto
	}
	r, ok, err := store.ReadReceipt(m.ID)
	if err != nil {
		return fileRetry{delay: time.Second}
	}
	if !ok || r.Status != store.Pending || r.PostedAt != 0 || r.Posting {
		return errPostVeto
	}
	if time.Since(time.UnixMilli(r.CreatedAt)) >= 24*time.Hour {
		return errPostVeto
	}
	if m.To.Thread != "" {
		b, err := lookupOwner(a.state, m.To.PeerKey, m.To.Thread, time.Now())
		if err != nil && !errors.Is(err, errThreadNotOwned) {
			return fileRetry{delay: time.Second}
		}
		peer, trusted := a.threadPeer(m.To.PeerKey)
		s, live := store.Read(m.From.Session)
		if err != nil || !b.owns(m.From.Session, m.To.PeerKey, m.To.RemoteID) || !trusted || peer.Channel != p.Channel || !live || !store.Live(s) {
			return errThreadNotOwned
		}
	}
	return nil
}

func (a *adapter) uploadSnapshots(ctx context.Context, m core.Message, p Peer, b *uploadBatch) error {
	left := attach.MaxBytes
	for _, f := range b.Files {
		left -= f.Size
	}
	for i := len(b.Files); i < len(m.Attachments); i++ {
		if err := a.fileGate(ctx, m, p); err != nil {
			return err
		}
		data, err := attach.ReadSnapshot(m.ID, i, m.Attachments[i], left)
		if err != nil {
			return fileProblem("attachment_unavailable")
		}
		name := filepath.Base(m.Attachments[i])
		id, err := a.client.upload(ctx, name, data, func() error { return a.fileGate(ctx, m, p) })
		if err != nil {
			return err
		}
		b.Files = append(b.Files, uploadFile{id, name, int64(len(data))})
		left -= int64(len(data))
		if err = a.saveBatch(m.ID, *b); err != nil {
			return err
		}
		a.retries.Done(m.ID) // a batch that makes progress is not failing
	}
	return nil
}

// fileDelay settles or postpones one outbound batch. Its result stops the whole queue and is
// set only when Slack throttles this app.
func (a *adapter) fileDelay(ctx context.Context, id string, err error) time.Duration {
	if errors.Is(err, errPostVeto) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return 0
	}
	if errors.Is(err, errThreadNotOwned) {
		failPost(id, store.ReasonThreadNotOwned, errThreadNotOwned.Error())
		return 0
	}
	var retry fileRetry
	if errors.As(err, &retry) {
		switch {
		case retry.throttle:
			_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { r.RetryAt = time.Now().Add(retry.delay).UnixMilli() })
			return retry.delay
		case retry.waiting || shareUncertain(id):
			a.retries.Wait(id, time.Now(), retry.delay)
			return 0
		case !a.retries.Failed(id, time.Now()):
			return 0
		}
		a.retries.Done(id)
	}
	var p fileProblem
	if !errors.As(err, &p) {
		p = "file_transfer_failed"
	}
	failPost(id, store.ReasonSlackError, string(p))
	return 0
}

// shareUncertain reports whether the files may already be in the channel. Then only the share's own
// reconciliation may settle the batch: calling it a failure would invite a duplicate.
func shareUncertain(id string) bool {
	r, ok, err := store.ReadReceipt(id)
	return err != nil || ok && r.CompletingFilesAt != 0
}

// complete persists the original IDs before taking the receipt intent. Only
// an explicit completion 429 lets a later pass call the one-shot method again.
func (a *adapter) complete(ctx context.Context, m core.Message, p Peer, b uploadBatch, comment string) error {
	if err := a.fileGate(ctx, m, p); err != nil {
		return err
	}
	stamp := time.Now().UnixMilli()
	r, ok, err := core.UpdateReceipt(m.ID, func(r *core.Receipt) {
		if r.Status == store.Pending && !r.Posting && r.PostedAt == 0 && r.CompletingFilesAt == 0 {
			r.CompletingFilesAt = stamp
		}
	})
	if err != nil {
		return fileRetry{delay: time.Second}
	}
	if !ok || r.CompletingFilesAt != stamp {
		return errPostVeto
	}
	if err = a.fileGate(ctx, m, p); err != nil {
		_, _, _ = core.UpdateReceipt(m.ID, func(r *core.Receipt) { r.CompletingFilesAt = 0 })
		return err
	}
	refs := make([]sharedID, len(b.Files))
	for i, f := range b.Files {
		refs[i] = sharedID{f.ID, f.Name}
	}
	err = a.client.completeFiles(ctx, refs, p.Channel, b.Thread, comment)
	var api *APIError
	if errors.As(err, &api) && api.RetryAfter > 0 {
		_, _, writeErr := core.UpdateReceipt(m.ID, func(r *core.Receipt) { r.CompletingFilesAt = 0; r.RetryAt = time.Now().Add(api.RetryAfter).UnixMilli() })
		if writeErr != nil {
			return fileRetry{delay: time.Second}
		}
		return fileRetry{delay: api.RetryAfter, throttle: true}
	}
	if err != nil {
		if errors.As(err, &api) && !errors.Is(err, ErrAmbiguous) {
			failure := fileFailure(err)
			var refused fileProblem
			if errors.As(failure, &refused) { // certainly not shared
				if _, _, e := core.UpdateReceipt(m.ID, func(r *core.Receipt) { r.CompletingFilesAt = 0 }); e != nil {
					return fileRetry{delay: time.Second}
				}
			}
			return failure
		}
		return fileRetry{delay: 3 * time.Second, waiting: true}
	}
	return nil
}

func settleCompletion(id string, at time.Time) {
	_, _, _ = core.UpdateReceipt(id, func(r *core.Receipt) { store.Settle(r, at.UnixMilli(), false) })
}

// No completion call is made in this path, even after a crash. The checked
// channel and root are persisted before releasing the receipt checkpoint.
func (a *adapter) reconcileShare(ctx context.Context, m core.Message, r core.Receipt) time.Duration {
	b, err := a.batchFor(m, r)
	if err != nil {
		if time.Since(time.UnixMilli(r.CompletingFilesAt)) >= 180*time.Second {
			settleCompletion(m.ID, time.Now())
			return 0
		}
		// Missing or unreadable evidence cannot make an uncertain share a definite rejection.
		return a.fileDelay(ctx, m.ID, fileRetry{delay: time.Second})
	}
	parent := b.Parent
	if parent == "" {
		if time.Since(time.UnixMilli(r.CompletingFilesAt)) >= 180*time.Second {
			settleCompletion(m.ID, time.Now())
			return 0
		}
		parts := strings.Split(b.PeerKey, "/")
		if len(parts) != 5 || parts[0] != a.identity.TeamID || parts[1] != a.identity.BotID {
			settleCompletion(m.ID, time.Now())
			return 0
		}
		parent = b.Thread
		for _, file := range b.Files {
			own := Peer{Channel: parts[2], BotID: a.identity.BotID, UserID: a.identity.UserID}
			f, e := a.client.info(ctx, file.ID, own)
			var shared string
			if e == nil && f.Name == file.Name && *f.Size == file.Size {
				shared = f.sharedParent(own.Channel, parent, b.Thread == "")
			}
			if shared == "" {
				if time.Since(time.UnixMilli(r.CompletingFilesAt)) >= 180*time.Second {
					settleCompletion(m.ID, time.Now())
					return 0
				}
				var retry fileRetry
				if errors.As(e, &retry) {
					return a.fileDelay(ctx, m.ID, retry)
				}
				return a.fileDelay(ctx, m.ID, fileRetry{delay: 3 * time.Second, waiting: true})
			}
			parent = shared
		}
		b.Parent = parent
		if err = a.saveBatch(m.ID, b); err != nil {
			return time.Second
		}
	}
	// For a bridge, the mark stays until the addressed post is recorded.
	if m.To.RemoteID != "" {
		return 0
	}
	current, applied, err := core.UpdateReceipt(m.ID, func(r *core.Receipt) {
		if r.Status != store.Pending || r.CompletingFilesAt == 0 {
			return
		}
		r.CompletingFilesAt = 0
		r.RetryAt = 0
		r.Status = store.Posted
		r.Transport = &store.Transport{Kind: store.TransportSlack, Thread: parent}
	})
	if err == nil && applied && current.Status == store.Posted {
		owner, p, at := receiptThread(current)
		if err = rememberThread(a.state, owner, p, at); err != nil {
			a.repairThreads = true
		}
		_ = os.Remove(a.uploadPath(m.ID))
	}
	return 0
}

func (a *adapter) sweepUploads(now time.Time) {
	files, _ := os.ReadDir(filepath.Join(a.state, "slack-uploads"))
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !strings.HasPrefix(id, "m") || !store.ValidMessageID(id) || !f.Type().IsRegular() {
			continue
		}
		r, ok, err := store.ReadReceipt(id)
		if err != nil {
			continue
		}
		if !ok || store.Terminal(r.Status) {
			_ = os.Remove(a.uploadPath(id))
			continue
		}
		if r.PostedAt == 0 && !r.Posting && r.CompletingFilesAt != 0 && now.Sub(time.UnixMilli(r.CompletingFilesAt)) >= 180*time.Second {
			var batch uploadBatch
			if err := readJSON(a.uploadPath(id), &batch); err != nil || batch.Parent == "" {
				settleCompletion(id, now)
			}
		}
	}
}
