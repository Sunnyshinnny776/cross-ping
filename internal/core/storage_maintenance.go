package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const (
	maintenanceInterval = time.Hour
	noticeCooldown      = 7 * 24 * time.Hour
	noticeThreshold     = int64(1 << 30)
	noticeRearm         = int64(768 << 20)
	maintenanceLock     = "attachment-maintenance"
)

// MaintenanceResult reports the private archive usage after a completed scan.
// ReclaimedBytes is the observed net decrease during a manual cleanup.
type MaintenanceResult struct {
	Usage          attach.Usage
	ReclaimedBytes int64
	Ran            bool
}

type maintenanceState struct {
	NextCheckAt      int64 `json:"nextCheckAt"`
	UsedBytes        int64 `json:"usedBytes"`
	Files            int   `json:"files"`
	LastWarningBytes int64 `json:"lastWarningBytes,omitempty"`
	NextNoticeAt     int64 `json:"nextNoticeAt,omitempty"`
	RetryTargetAt    int64 `json:"retryTargetAt,omitempty"`
}

type maintenanceMode int

const (
	backgroundMaintenance maintenanceMode = iota
	startupMaintenance
	manualMaintenance
)

type storageMaintainer struct {
	measure func() (attach.Usage, error)
	prune   func(int64) error
	notify  func(context.Context, store.Session, int64, int) error
}

func attachmentMaintainer() storageMaintainer {
	return storageMaintainer{measure: attach.StorageUsage, prune: PruneReceipts, notify: SendStorageNotice}
}

// MaintainAttachments coordinates every caller through the private state directory.
// Manual runs ignore the hourly schedule; their caller receives the result directly.
func MaintainAttachments(ctx context.Context, at int64, preferredSession string, manual bool) (MaintenanceResult, error) {
	mode := backgroundMaintenance
	if manual {
		mode = manualMaintenance
	}
	return attachmentMaintainer().run(ctx, at, preferredSession, mode)
}

// MaintainAttachmentsOnStart leaves any warning to a background caller. Registering
// a session must not wait for a second host's wake command.
func MaintainAttachmentsOnStart(at int64) error {
	_, err := attachmentMaintainer().run(context.Background(), at, "", startupMaintenance)
	return err
}

// Only damaged contents in a successfully opened regular state file are
// recoverable. An unexpected object or inaccessible file is never replaced.
var errDamagedMaintenance = errors.New("damaged attachment maintenance state")

func readMaintenance(path string) (maintenanceState, error) {
	var state maintenanceState
	f, err := openMaintenanceState(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return state, err
	}
	if !info.Mode().IsRegular() {
		return state, fmt.Errorf("attachment maintenance state is not a regular file: %s", path)
	}
	const maxSize = 16 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return state, err
	}
	if len(data) > maxSize {
		return state, errDamagedMaintenance
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' {
		return state, errDamagedMaintenance
	}
	// An absent or null required field leaves its negative sentinel intact.
	state.NextCheckAt, state.UsedBytes, state.Files = -1, -1, -1
	if err := json.Unmarshal(data, &state); err != nil {
		return state, errDamagedMaintenance
	}
	if state.UsedBytes < 0 || state.Files < 0 || state.LastWarningBytes < 0 || state.NextCheckAt < 0 || state.NextNoticeAt < 0 || state.RetryTargetAt < 0 {
		return state, errDamagedMaintenance
	}
	return state, nil
}

func (s maintenanceState) scanDue(at int64) bool {
	// A substantial backwards clock correction must not stop maintenance. Allow
	// a little skew between callers that obtained their timestamps concurrently.
	return at >= s.NextCheckAt || s.NextCheckAt-at > (maintenanceInterval+time.Minute).Milliseconds()
}

func (s maintenanceState) noticeDue(at int64, preferred string) bool {
	if at < s.NextNoticeAt || s.UsedBytes < noticeThreshold || s.UsedBytes-s.LastWarningBytes < noticeThreshold {
		return false
	}
	if at >= s.RetryTargetAt {
		return true
	}
	// A newly registered host can pick up an outstanding warning without
	// waiting for an additional scan or polling all sessions on every call.
	return preferred != "" && liveMaintenanceTarget(preferred)
}

func liveMaintenanceTarget(id string) bool {
	s, ok := store.Read(id)
	return ok && store.Live(s)
}

func maintenanceTarget(preferred string) (store.Session, error) {
	if preferred != "" {
		if session, ok := store.Read(preferred); ok && store.Live(session) {
			return session, nil
		}
	}
	sessions, err := store.Online()
	if err != nil {
		return store.Session{}, err
	}
	var best store.Session
	for _, session := range sessions {
		if best.Session == "" || session.UpdatedAt > best.UpdatedAt || session.UpdatedAt == best.UpdatedAt && session.Session < best.Session {
			best = session
		}
	}
	return best, nil
}

func (m storageMaintainer) run(ctx context.Context, at int64, preferred string, mode maintenanceMode) (MaintenanceResult, error) {
	var result MaintenanceResult
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if mode != manualMaintenance && !store.Enabled() {
		return result, nil
	}
	dir, err := paths.StateDir()
	if err != nil {
		return result, err
	}
	path := filepath.Join(dir, maintenanceLock+".json")
	state, err := readMaintenance(path)
	if err != nil && !errors.Is(err, errDamagedMaintenance) {
		return result, err
	}
	if err == nil && mode != manualMaintenance && !state.scanDue(at) && (mode != backgroundMaintenance || !state.noticeDue(at, preferred)) {
		return result, nil
	}

	lock, ok, err := store.TryLock(maintenanceLock)
	if err != nil {
		return result, err
	}
	if !ok {
		if mode == manualMaintenance {
			return result, errors.New("attachment cleanup is already running; try again after it finishes")
		}
		return result, nil
	}
	defer lock.Release()

	state, err = readMaintenance(path)
	switch {
	case errors.Is(err, errDamagedMaintenance):
		// Another session may have already seen a warning before metadata was
		// damaged. Restore the schedule with a conservative cooldown.
		state = maintenanceState{NextNoticeAt: at + noticeCooldown.Milliseconds()}
	case err != nil:
		return result, err
	}
	if mode == manualMaintenance || state.scanDue(at) {
		// Reserve this interval before the expensive work. A failing disk or an
		// interrupted process must not trigger a full scan on every message.
		state.NextCheckAt = at + maintenanceInterval.Milliseconds()
		state.UsedBytes, state.Files = 0, 0 // An incomplete scan cannot justify a storage warning.
		if err = store.WriteJSON(path, state); err != nil {
			return result, err
		}
		var before attach.Usage
		if mode == manualMaintenance {
			if before, err = m.measure(); err != nil {
				return result, err
			}
		}
		if err = m.prune(at); err != nil {
			return result, err
		}
		result.Usage, err = m.measure()
		if err != nil {
			return result, err
		}
		result.Ran = true
		result.ReclaimedBytes = max(int64(0), before.Bytes-result.Usage.Bytes)
		state.UsedBytes, state.Files = result.Usage.Bytes, result.Usage.Files
		state.RetryTargetAt = 0
		if state.UsedBytes < noticeRearm {
			// End the high-usage episode, preserving the hard time cooldown.
			state.LastWarningBytes = 0
		}
		if err = store.WriteJSON(path, state); err != nil {
			return result, err
		}
	}
	if mode != backgroundMaintenance || !state.noticeDue(at, preferred) {
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	target, err := maintenanceTarget(preferred)
	if err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if target.Session == "" {
		state.RetryTargetAt = at + time.Minute.Milliseconds()
		return result, store.WriteJSON(path, state)
	}
	// Reserve the cooldown before delivery. A crash after queuing or an
	// uncertain send outcome must not wake another session for the same event.
	state.NextNoticeAt = at + noticeCooldown.Milliseconds()
	state.RetryTargetAt = 0
	if err = store.WriteJSON(path, state); err != nil {
		return result, err
	}
	if err = m.notify(ctx, target, state.UsedBytes, state.Files); err != nil {
		return result, err
	}
	state.LastWarningBytes = state.UsedBytes
	return result, store.WriteJSON(path, state)
}
