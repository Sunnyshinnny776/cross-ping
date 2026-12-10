package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
)

// A Codex session's outstanding short wake: at most one wake per session is being submitted or
// waits in Codex for its turn; later sends share it.
const (
	codexWakesDir = "codex-wakes"

	WakeSubmitting = "submitting" // codex queue is running for it
	WakeSubmitted  = "submitted"  // codex queue accepted it; its turn has not arrived yet

	// LegacyCodexWakePrompt is the wake prompt of a message without a summary, and of every wake of
	// earlier versions, whose markers recorded no text.
	LegacyCodexWakePrompt = "Cross Ping 有新消息"

	// submittedWakeLifetime bounds how long an accepted wake that never arrives (for example
	// discarded in Codex) holds back new wakes.
	submittedWakeLifetime = 30 * time.Minute
)

// CodexWake is the marker codex-wakes/<session>.json.
type CodexWake struct {
	Generation      string `json:"generation"`
	State           string `json:"state"`
	Ref             string `json:"ref,omitempty"`
	HostPID         int    `json:"hostPid,omitempty"`
	HostStartedAt   int64  `json:"hostStartedAt,omitempty"`
	SenderPID       int    `json:"senderPid"`
	SenderStartedAt int64  `json:"senderStartedAt,omitempty"`
	SubmitBy        int64  `json:"submitBy"`
	MessageID       string `json:"messageId,omitempty"` // the message whose send submitted this wake
	Text            string `json:"text,omitempty"`      // the prompt submitted; "" in earlier markers
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

func codexWakeFile(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	dir, err := subdir(codexWakesDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

func codexWakeLock(id string) string { return "codexwake-" + id }

// pending reports whether w still stands for a wake that will start a turn of target: the same
// host instance, and either accepted recently or being submitted by a live sender before its
// deadline. Anything else — a restarted session, a crashed sender, a passed deadline — is stale.
func (w CodexWake) pending(target Session, at int64) bool {
	if w.HostPID != target.HostPID || w.HostStartedAt != target.HostStartedAt {
		return false
	}
	switch w.State {
	case WakeSubmitted:
		return at-w.UpdatedAt < submittedWakeLifetime.Milliseconds()
	case WakeSubmitting:
		if at > w.SubmitBy || w.SenderPID <= 0 || !proc.Alive(w.SenderPID) {
			return false
		}
		if w.SenderStartedAt > 0 {
			if started, ok := proc.StartTime(w.SenderPID); ok && abs(started-w.SenderStartedAt) > startTimeTolerance {
				return false // the sender's PID was reused
			}
		}
		return true
	}
	return false
}

// BeginCodexWake decides, under the session's wake lock, whether this sender submits a wake to
// target: when a pending wake exists the send shares it (shared true); otherwise a new generation is
// recorded as submitting until submitBy, with the message it is for and the exact prompt text, and
// returned. The lock is never held while codex runs.
func BeginCodexWake(target Session, submitBy int64, messageID, text string) (generation string, shared bool, err error) {
	path, err := codexWakeFile(target.Session)
	if err != nil {
		return "", false, err
	}
	err = WithLock(codexWakeLock(target.Session), func() error {
		at := now()
		var current CodexWake
		if ReadJSON(path, &current) && current.pending(target, at) {
			shared = true
			return nil
		}
		started, _ := proc.StartTime(os.Getpid())
		w := CodexWake{Generation: randomHex(8), State: WakeSubmitting, HostPID: target.HostPID,
			HostStartedAt: target.HostStartedAt, SenderPID: os.Getpid(), SenderStartedAt: started,
			SubmitBy: submitBy, MessageID: messageID, Text: text, CreatedAt: at, UpdatedAt: at}
		if err := WriteJSON(path, w); err != nil {
			return err
		}
		generation = w.Generation
		return nil
	})
	return generation, shared, err
}

// FinishCodexWake records the result of submitting generation: accepted keeps the marker as
// submitted, otherwise it is removed so the next send retries. A result for a generation that is no
// longer current (its turn already arrived, or a newer wake replaced it) changes nothing.
func FinishCodexWake(id, generation string, accepted bool, ref string) error {
	path, err := codexWakeFile(id)
	if err != nil {
		return err
	}
	return WithLock(codexWakeLock(id), func() error {
		var current CodexWake
		if !ReadJSON(path, &current) || current.Generation != generation || current.State != WakeSubmitting {
			return nil
		}
		if !accepted {
			return removeFile(path)
		}
		current.State, current.Ref, current.UpdatedAt = WakeSubmitted, ref, now()
		return WriteJSON(path, current)
	})
}

// clearCodexWake removes the marker of session id, whatever its generation: its wake turn arrived.
func clearCodexWake(id string) error {
	path, err := codexWakeFile(id)
	if err != nil {
		return err
	}
	return WithLock(codexWakeLock(id), func() error { return removeFile(path) })
}

// ReadCodexWake returns the marker of session id, for diagnostics and tests.
func ReadCodexWake(id string) (CodexWake, bool) {
	path, err := codexWakeFile(id)
	if err != nil {
		return CodexWake{}, false
	}
	var w CodexWake
	return w, ReadJSON(path, &w)
}

// WakeTurn says whether a prompt was verified as the wake turn of the session's current marker, and
// which message submitted that wake.
type WakeTurn struct {
	Verified  bool
	MessageID string
}

// takeCodexWake removes the marker of session id when prompt is exactly the text it submitted (an
// earlier marker without text submitted LegacyCodexWakePrompt). Any other prompt — an older
// generation arriving late, or text typed to look like a wake — leaves the marker alone.
func takeCodexWake(id, prompt string) (WakeTurn, error) {
	path, err := codexWakeFile(id)
	if err != nil {
		return WakeTurn{}, err
	}
	var turn WakeTurn
	err = WithLock(codexWakeLock(id), func() error {
		var current CodexWake
		if !ReadJSON(path, &current) {
			return nil
		}
		text := current.Text
		if text == "" {
			text = LegacyCodexWakePrompt
		}
		if strings.TrimSpace(prompt) != text {
			return nil
		}
		if err := removeFile(path); err != nil {
			return err
		}
		turn = WakeTurn{Verified: true, MessageID: current.MessageID}
		return nil
	})
	return turn, err
}

// Errors of ClaimCodexWakeTurn that mean "not known to be empty".
var (
	ErrInboxBusy      = errors.New("another consumer is reading the inbox")
	ErrInboxUnsettled = errors.New("the inbox holds messages that can't be delivered yet")
)

// ClaimCodexWakeTurn handles a prompt that looks like a wake of Codex session id. When prompt is
// exactly the text the session's current marker submitted, it removes the marker first — the wake
// turn is here, so later sends must wake again — and turn names the message that submitted it; any
// other prompt leaves the marker and verifies nothing. Either way it then claims the inbox like
// ClaimInbox. A non-nil claim must be confirmed or aborted. empty is true only when the inbox lock
// was taken and both the inbox and the claimed directory were read and hold nothing; a busy lock
// (ErrInboxBusy), messages that can't be delivered yet (ErrInboxUnsettled) and I/O errors are
// reported as errors, never as empty.
func ClaimCodexWakeTurn(id, prompt string) (claim *Claim, messages []Message, turn WakeTurn, empty bool, err error) {
	if !ValidSessionID(id) {
		return nil, nil, turn, false, fmt.Errorf("invalid session id %q", id)
	}
	if turn, err = takeCodexWake(id, prompt); err != nil {
		return nil, nil, WakeTurn{}, false, fmt.Errorf("couldn't clear the wake of %s: %w", id, err)
	}
	lock, ok, err := TryLock("inbox-" + id)
	if err != nil {
		return nil, nil, turn, false, err
	}
	if !ok {
		return nil, nil, turn, false, ErrInboxBusy
	}
	claim, messages, err = claimLocked(lock, []string{inboxDir, id}, []string{claimedDir, id}, true)
	if err != nil || claim != nil {
		return claim, messages, turn, false, err // the claim holds the lock; an error released it
	}
	defer lock.Release() // kept for the check below
	root, err := paths.StateDir()
	if err != nil {
		return nil, nil, turn, false, err
	}
	for _, dir := range []string{filepath.Join(root, inboxDir, id), filepath.Join(root, claimedDir, id)} {
		count, err := countJSON(dir)
		if err != nil {
			return nil, nil, turn, false, err
		}
		if count > 0 {
			return nil, nil, turn, false, ErrInboxUnsettled
		}
	}
	return nil, nil, turn, true, nil
}

// ClaimCodexWakeInbox is ClaimCodexWakeTurn for the legacy prompt, kept for the current hook and
// MCP callers until they pass the prompt they received.
func ClaimCodexWakeInbox(id string) (claim *Claim, messages []Message, empty bool, err error) {
	claim, messages, _, empty, err = ClaimCodexWakeTurn(id, LegacyCodexWakePrompt)
	return claim, messages, empty, err
}

// countJSON counts the *.json entries of dir; a missing directory has none, any other read error is
// returned.
func countJSON(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			count++
		}
	}
	return count, nil
}
