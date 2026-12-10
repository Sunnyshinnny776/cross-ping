package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// AgyAppWakePrompt starts a turn in an idle Antigravity App conversation; its PreInvocation hook
// then delivers the waiting messages, so the prompt carries none of them.
const AgyAppWakePrompt = "[cross-ping inbox] A teammate message is waiting in the local cross-ping inbox. " +
	"Read the message context supplied by the hook and handle it within this session's permissions. " +
	"If there is no supplied message, stop without taking any action."

// agentAPITimeout bounds one agentapi send-message. The App can take several seconds to accept a
// prompt on a busy machine; a timeout is treated as possibly accepted by wakeIdle.
var agentAPITimeout = 30 * time.Second

// oldestPending identifies a conversation's pending batch; tests replace it.
var oldestPending = store.OldestPending

// AgyAppSidecar runs as the Sidecar the Antigravity App starts. It returns at once, with
// status 0 so that the App does not restart it, when it was not started by an App host with
// agentapi; otherwise it wakes the host's idle conversations until the App or the signal ends it.
func AgyAppSidecar(ctx context.Context, diagnostics io.Writer) error {
	parent := os.Getppid()
	provider, host, found := proc.FindHost(parent)
	agentAPI, err := exec.LookPath("agentapi")
	if !found || provider != proc.ProviderAgy || !proc.AppHost(host) || err != nil ||
		!filepath.IsAbs(os.Getenv("ANTIGRAVITY_EXECUTABLE_DATA_DIR")) {
		fmt.Fprintln(diagnostics, "cross-ping: agy-app-sidecar runs only as an Antigravity App Sidecar with agentapi.")
		return nil
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The App keeps the Sidecar's stderr in sidecar_data/<name>/logs.
	fmt.Fprintf(diagnostics, "%s cross-ping Sidecar: watching Antigravity App host %d\n", time.Now().Format(time.RFC3339), host)
	send := func(ctx context.Context, id string) error { return sendWake(ctx, agentAPI, id) }
	var lock *store.Lock
	defer func() {
		if lock != nil {
			lock.Release()
		}
	}()
	attempts := map[string]wakeAttempt{}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil && os.Getppid() == parent && proc.Alive(host) {
		if store.Enabled() && store.CurrentOptions().Wake {
			if lock == nil {
				lock, _, _ = store.TryLock(fmt.Sprintf("agy-app-sidecar-%d", host))
			}
			if lock != nil {
				wakeIdle(ctx, host, attempts, time.Now(), send, diagnostics)
			}
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
	return nil
}

// sendWake asks agentapi to start a turn in conversation id, allowing agentAPITimeout. A failure carries
// the exit status and the first line of agentapi's stderr, cut to 200 characters; a timeout is
// context.DeadlineExceeded.
func sendWake(ctx context.Context, agentAPI, id string) error {
	ctx, cancel := context.WithTimeout(ctx, agentAPITimeout)
	defer cancel()
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, agentAPI, "send-message", id, AgyAppWakePrompt)
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if r := []rune(line); len(r) > 200 {
			line = string(r[:200])
		}
		return fmt.Errorf("%v: %s", err, line)
	}
	return nil
}

// wakeAttempt is the last nudge of one conversation, for the batch starting at message first.
type wakeAttempt struct {
	first    string
	accepted bool
	delay    time.Duration
	retryAt  time.Time
}

// wakeIdle nudges each idle, live agy conversation of host that has pending messages, once per
// batch: the oldest pending message stays the same while later ones arrive, and after the App
// accepts a nudge the hook owns that batch. A failed nudge is retried with backoff; a timed-out
// one may have been accepted, so it waits 60 seconds for the hook first. Each nudge is logged as
// one line with the address, the batch's first message ID and the outcome, never message text.
func wakeIdle(ctx context.Context, host int, attempts map[string]wakeAttempt, now time.Time, send func(context.Context, string) error, log io.Writer) {
	sessions, err := store.Online()
	if err != nil {
		return
	}
	hosted := func(s store.Session) bool { return s.Provider == proc.ProviderAgy && s.HostPID == host }
	active := map[string]bool{}
	for _, s := range sessions {
		if ctx.Err() != nil {
			return
		}
		if !hosted(s) {
			continue
		}
		first, ok := oldestPending(s.Session)
		if !ok {
			continue
		}
		active[s.Session] = true
		if s.Status != store.StatusIdle {
			continue
		}
		previous, seen := attempts[s.Session]
		same := seen && previous.first == first
		if same && (previous.accepted || now.Before(previous.retryAt)) {
			continue
		}
		// A prompt may have started since the listing: recheck just before sending.
		current, ok := store.Read(s.Session)
		if again, pending := oldestPending(s.Session); !ok || !hosted(current) || current.Status != store.StatusIdle ||
			!store.Live(current) || !pending || again != first || !store.Enabled() || !store.CurrentOptions().Wake {
			continue
		}
		err := send(ctx, s.Session)
		prefix := fmt.Sprintf("%s wake %s batch %s", now.Format(time.RFC3339), current.Address(), first)
		if err == nil {
			attempts[s.Session] = wakeAttempt{first: first, accepted: true}
			fmt.Fprintf(log, "%s: accepted\n", prefix)
			continue
		}
		delay := 2 * time.Second
		if same {
			delay = min(time.Minute, 2*previous.delay)
		}
		outcome := "failed: " + err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			delay, outcome = time.Minute, "timed out"
		}
		attempts[s.Session] = wakeAttempt{first: first, delay: delay, retryAt: now.Add(delay)}
		fmt.Fprintf(log, "%s: %s; retry in %v\n", prefix, outcome, delay)
	}
	for id := range attempts {
		if !active[id] {
			delete(attempts, id)
		}
	}
}
