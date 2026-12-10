package feishu

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// uuidWindow is how long Feishu deduplicates a repeated post with the same uuid. An
// unconfirmed file post older than this may have happened and cannot be retried safely.
const uuidWindow = 50 * time.Minute

const scopeDiagnostic = "The Feishu app lacks a required permission. Add im:resource and publish a new app version."

// uploadFile is one file's progress. Neither tokens nor URLs are recorded.
type uploadFile struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	FileKey   string `json:"fileKey,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	SendingAt int64  `json:"sendingAt,omitempty"`
}

type uploadCheckpoint struct {
	Peer  string       `json:"peerKey"`
	Root  string       `json:"root,omitempty"`
	Files []uploadFile `json:"files"`
}

func uploadPath(state, mid string) string { return filepath.Join(state, "feishu-uploads", mid+".json") }

func (cp uploadCheckpoint) save(state, mid string) error {
	if err := paths.Prepare(filepath.Join(state, "feishu-uploads")); err != nil {
		return err
	}
	return store.WriteJSON(uploadPath(state, mid), cp)
}

// mayBeShared reports whether any file message was posted or may have been.
func (cp uploadCheckpoint) mayBeShared() bool {
	for _, f := range cp.Files {
		if f.SendingAt > 0 || f.MessageID != "" {
			return true
		}
	}
	return false
}

// markShared records in the receipt that the files may be in the group from now on, so that
// nothing ends the message as undelivered or expired. It reports false if the message has ended.
func markShared(id string, now time.Time) bool {
	r, _, err := core.UpdateReceipt(id, func(r *core.Receipt) {
		if r.Status == store.Pending && r.PostedAt == 0 && r.CompletingFilesAt == 0 {
			r.CompletingFilesAt = now.UnixMilli()
		}
	})
	return err == nil && r.Status == store.Pending && r.PostedAt == 0 && r.CompletingFilesAt != 0
}

// fileFailure ends an outbound batch with a definite reason.
type fileFailure struct{ code, reason string }

func (f fileFailure) Error() string { return f.reason }

// checkpointFor reads the batch progress, or measures the private snapshots once.
func (a *adapter) checkpointFor(m core.Message) (uploadCheckpoint, error) {
	var cp uploadCheckpoint
	err := readJSON(uploadPath(a.state, m.ID), &cp)
	if err == nil {
		if cp.Peer != m.To.PeerKey || cp.Root != m.To.Thread || len(cp.Files) != len(m.Attachments) {
			return cp, errors.New("Feishu upload checkpoint does not match its message")
		}
		return cp, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return cp, err
	}
	cp = uploadCheckpoint{Peer: m.To.PeerKey, Root: m.To.Thread}
	budget := attach.MaxBytes
	for i, path := range m.Attachments {
		data, err := attach.ReadSnapshot(m.ID, i, path, budget)
		if err != nil {
			return cp, fileFailure{store.ReasonAttachmentRejected, "The attachment snapshot is unavailable."}
		}
		if len(data) == 0 {
			return cp, fileFailure{store.ReasonAttachmentRejected, "Feishu doesn't accept empty files."}
		}
		if len(data) > MaxFileBytes {
			return cp, fileFailure{store.ReasonAttachmentRejected, "Feishu accepts files of at most 30 MB each."}
		}
		budget -= int64(len(data))
		sum := sha256.Sum256(data)
		cp.Files = append(cp.Files, uploadFile{Name: filepath.Base(path), Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
	}
	return cp, cp.save(a.state, m.ID)
}

// sendFiles uploads each snapshot and posts it as a file message, resuming from the
// checkpoint. ok is true when every file message exists. delay is set only when Feishu throttles
// this app; a batch that fails by itself is tried again later without holding up others.
func (a *adapter) sendFiles(ctx context.Context, m core.Message, now time.Time) (refs []FileRef, delay time.Duration, ok bool) {
	if !a.retries.Due(m.ID, now) {
		return nil, 0, false
	}
	defer func() {
		if ok {
			a.retries.Done(m.ID)
		}
	}()
	cp, err := a.checkpointFor(m)
	var failure fileFailure
	if errors.As(err, &failure) {
		failPost(m.ID, failure.code, failure.reason)
		return nil, 0, false
	}
	if err != nil {
		return nil, a.tryFilesLater(ctx, m.ID), false
	}
	for i := range cp.Files {
		f := &cp.Files[i]
		if ctx.Err() != nil || !enabled(a.home) || !stillPending(m.ID) {
			return nil, 0, false
		}
		if f.FileKey == "" {
			data, err := attach.ReadSnapshot(m.ID, i, m.Attachments[i], f.Size)
			if err != nil || int64(len(data)) != f.Size || hashOf(data) != f.SHA256 {
				failPost(m.ID, store.ReasonAttachmentRejected, "The attachment snapshot changed; retry the send.")
				return nil, 0, false
			}
			if f.FileKey, err = a.client.Upload(ctx, f.Name, data); err != nil {
				return nil, a.fileError(ctx, m.ID, err), false
			}
			if err = cp.save(a.state, m.ID); err != nil {
				return nil, a.tryFilesLater(ctx, m.ID), false
			}
		}
		if f.MessageID != "" {
			continue
		}
		if f.SendingAt > 0 && now.Sub(time.UnixMilli(f.SendingAt)) >= uuidWindow {
			_, _, _ = core.UpdateReceipt(m.ID, func(r *core.Receipt) {
				r.Status, r.ReasonCode, r.Reason = store.Unconfirmed, store.ReasonPostInterrupted, interruptedReason
			})
			return nil, 0, false
		}
		root := cp.Root
		if root == "" && i > 0 {
			root = cp.Files[0].MessageID
		}
		firstTry := f.SendingAt == 0
		if firstTry {
			f.SendingAt = now.UnixMilli()
			if err = cp.save(a.state, m.ID); err != nil {
				return nil, a.tryFilesLater(ctx, m.ID), false
			}
		}
		if !markShared(m.ID, now) {
			return nil, 0, false
		}
		sent, err := a.client.SendFile(ctx, a.config.ChatID, root, f.FileKey, "f-"+m.ID+"-"+strconv.Itoa(i))
		if err != nil {
			if errors.Is(err, ErrAmbiguous) {
				return nil, a.tryFilesLater(ctx, m.ID), false // the same uuid makes the retry safe
			}
			if firstTry { // refused outright, so this file is certainly not in the group
				f.SendingAt = 0
				if cp.save(a.state, m.ID) != nil {
					return nil, a.tryFilesLater(ctx, m.ID), false
				}
				if !cp.mayBeShared() {
					if _, _, e := core.UpdateReceipt(m.ID, func(r *core.Receipt) { r.CompletingFilesAt = 0 }); e != nil {
						return nil, a.tryFilesLater(ctx, m.ID), false
					}
				}
			}
			return nil, a.fileError(ctx, m.ID, err), false
		}
		f.MessageID = sent.MessageID
		if err = cp.save(a.state, m.ID); err != nil {
			return nil, a.tryFilesLater(ctx, m.ID), false
		}
		a.retries.Done(m.ID) // a batch that makes progress is not failing
	}
	for _, f := range cp.Files {
		refs = append(refs, FileRef{MessageID: f.MessageID, Name: f.Name, Size: f.Size, SHA256: f.SHA256})
	}
	return refs, 0, true
}

func stillPending(id string) bool {
	r, ok, err := store.ReadReceipt(id)
	return err == nil && ok && r.Status == store.Pending && r.PostedAt == 0
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// tryFilesLater postpones one outbound batch, or ends it after it has failed for too long. It
// returns no delay for the rest of the queue.
func (a *adapter) tryFilesLater(ctx context.Context, id string) time.Duration {
	if ctx.Err() != nil {
		return 0 // interrupted, which says nothing about the files
	}
	if a.retries.Failed(id, time.Now()) {
		a.retries.Done(id)
		failPost(id, store.ReasonFeishuError, "The files could not be transferred to Feishu.")
	}
	return 0
}

// fileError settles a definite refusal and returns the delay that a throttle asks for.
func (a *adapter) fileError(ctx context.Context, id string, err error) time.Duration {
	var api *APIError
	switch {
	case missingScope(err):
		a.logf("%s", scopeDiagnostic)
		failPost(id, store.ReasonFeishuError, scopeDiagnostic)
	case errors.As(err, &api) && api.RetryAfter > 0:
		return api.RetryAfter
	case errors.As(err, &api) && api.Code != 0 && !tokenCodes[api.Code]:
		failPost(id, store.ReasonFeishuError, api.Error())
	default:
		return a.tryFilesLater(ctx, id)
	}
	return 0
}

// pruneUploads removes checkpoints of settled sends.
func pruneUploads(state string, now time.Time) {
	dir := filepath.Join(state, "feishu-uploads")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !store.ValidMessageID(id) || !f.Type().IsRegular() {
			continue
		}
		r, found, err := store.ReadReceipt(id)
		info, infoErr := f.Info()
		if err == nil && (!found || store.Terminal(r.Status) || r.PostedAt > 0) && infoErr == nil && now.Sub(info.ModTime()) >= time.Hour {
			_ = os.Remove(filepath.Join(dir, f.Name()))
		}
	}
}

// fileProblem refuses a batch with a file_error code; fileRetry asks to try again later.
type fileProblem string

func (p fileProblem) Error() string { return string(p) }

type fileRetry struct {
	delay    time.Duration
	throttle bool // Feishu asked this app to slow down, so everything waits
}

func (r fileRetry) Error() string { return fmt.Sprintf("retry after %s", r.delay) }

// localFileID is the attach directory name of one Feishu file. The real message ID
// stays in the authenticated packet and decision record.
func localFileID(peerKey string, f FileRef) string {
	return "F" + strings.ToUpper(digest(peerKey + "/" + f.MessageID)[:32])
}

// fileMessageMatches checks a file message as this app reads it against the batch: a
// file in this group under root, not from a person, and from the peer when the sender is
// given as an open_id. The authenticated packet's SHA-256 binds the bytes in any case.
func fileMessageMatches(m FileMessage, chat, root, peer string) bool {
	if m.Type != "file" || m.Chat != chat || !fileKey.MatchString(m.FileKey) || m.SenderType == "user" ||
		m.SenderIDType == "open_id" && m.SenderID != peer {
		return false
	}
	if m.MessageID == root {
		return m.Root == "" // the first file of a new conversation is its root
	}
	return m.Root == root
}

// fileFailureFor classifies a read or download error as a refusal or a later retry.
func fileFailureFor(a *adapter, err error) error {
	var api *APIError
	switch {
	case missingScope(err):
		a.logf("%s", scopeDiagnostic)
		return fileProblem("missing_resource_permission")
	case errors.As(err, &api) && api.RetryAfter > 0:
		return fileRetry{api.RetryAfter, true}
	case errors.As(err, &api) && api.Code != 0 && !tokenCodes[api.Code]:
		return fileProblem("file_download_refused")
	}
	return fileRetry{delay: time.Second}
}

// downloadFiles fetches every file of an authenticated batch with this app's own file
// key, checks each size and SHA-256, then saves the batch as a unit through attach.
func (a *adapter) downloadFiles(ctx context.Context, item stagedEvent, files []FileRef, id string) ([]string, error) {
	data := map[string][]byte{}
	manifest := make([]attach.Download, 0, len(files))
	for _, f := range files {
		m, err := a.client.ReadMessage(ctx, f.MessageID)
		if err != nil {
			return nil, fileFailureFor(a, err)
		}
		if !fileMessageMatches(m, a.config.ChatID, item.Message.thread(), peerOpenID(item.Peer)) {
			return nil, fileProblem("invalid_file_owner_or_type")
		}
		b, err := a.client.Download(ctx, f.MessageID, m.FileKey, f.Size)
		switch {
		case errors.Is(err, errFileSize):
			return nil, fileProblem("file_size_mismatch")
		case err != nil:
			return nil, fileFailureFor(a, err)
		}
		if hashOf(b) != f.SHA256 {
			return nil, fileProblem("file_hash_mismatch")
		}
		local := localFileID(item.Peer, f)
		data[local] = b
		manifest = append(manifest, attach.Download{ID: local, Name: f.Name, Size: f.Size})
	}
	saved, err := attach.SaveDownloads(item.Day, id, manifest, func(local string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data[local])), nil
	})
	if err != nil {
		if errorCode.MatchString(err.Error()) {
			return nil, fileProblem(err.Error())
		}
		return nil, fileProblem("cannot_save_attachment")
	}
	return saved, nil
}
