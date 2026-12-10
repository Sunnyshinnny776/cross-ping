package hook

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Watch is a Claude asyncRewake handler. stderr is part of its protocol:
// a complete envelope and exit 2 request a wake; internal failures stay quiet.
func Watch(ctx context.Context, args []string, input io.Reader, stderr io.Writer) int {
	if len(args) != 6 || !strings.EqualFold(args[0], "--provider") || args[1] != "claude" || !strings.EqualFold(args[2], "--managed-by") || args[3] != "cross-ping" || !strings.EqualFold(args[4], "--agent-home") || !filepath.IsAbs(args[5]) || !watchEnabled() {
		return 0
	}
	var p struct {
		ID    string `json:"session_id"`
		Event string `json:"hook_event_name"`
	}
	data, err := io.ReadAll(input)
	if err != nil || json.Unmarshal(data, &p) != nil || !store.ValidSessionID(p.ID) {
		return 0
	}
	if p.Event != "" && p.Event != "SessionStart" && p.Event != "Stop" {
		return 0
	}
	parent := os.Getppid()
	provider, pid, ok := proc.FindHost(parent)
	if !ok || provider != "claude" {
		return 0
	}
	if _, ok, err := setup.RegisteredHome(provider, args[5]); err != nil || !ok {
		return 0
	}

	deadline := time.Now().Add(shorterDuration("CROSS_PING_WATCH_SECONDS", "s", watchLimit))
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	tick := time.NewTicker(shorterDuration("CROSS_PING_POLL_MS", "ms", time.Second))
	defer tick.Stop()
	alive := func() bool {
		return ctx.Err() == nil && time.Now().Before(deadline) && os.Getppid() == parent && proc.Alive(parent) && proc.Alive(pid) && watchEnabled()
	}
	matches := func() bool {
		s, ok := store.Read(p.ID)
		return ok && s.Provider == provider && s.HostPID == pid && s.Home == args[5] && store.Live(s)
	}
	// SessionStart's synchronous registration and async handler can start in
	// either order. Never take ownership until this host's registration exists.
	registerBy := time.Now().Add(10 * time.Second)
	for !matches() {
		if p.Event == "Stop" || !alive() || !time.Now().Before(registerBy) {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
	}
	if !alive() {
		return 0
	}
	token, err := store.ClaimWatcher(p.ID)
	if err != nil {
		return 0
	}
	active := func() bool { return alive() && matches() && store.WatcherOwned(p.ID, token) }
	var lock *store.Lock
	defer func() { lock.Release() }()
	for active() {
		if lock == nil {
			lock, _, err = store.TryLock("watch-" + p.ID)
			if err != nil {
				return 0
			}
		}
		if lock != nil && store.PendingCount(p.ID) > 0 {
			claim, msgs, err := store.ClaimInbox(p.ID)
			if err != nil {
				return 0
			}
			if claim != nil {
				defer claim.Abort() // safe after Confirm; releases the claim on every early exit
				parts := []string{core.NoticeReminder}
				for _, m := range msgs {
					parts = append(parts, core.FormatEnvelope(m))
				}
				if !active() {
					return 0
				}
				if err := writeAndFlush(stderr, []byte(strings.Join(parts, "\n\n")+"\n")); err != nil || !active() {
					return 0
				}
				// Host output succeeded. A metadata failure leaves unconfirmed mail
				// recoverable; it cannot retract the wake request or justify a second output.
				_ = claim.Confirm(store.TransportClaudeRewake)
				return 2
			}
		}
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
	}
	// The delivery lock is ours. The durable token may already belong to the
	// replacement; only session-end/offline cleanup removes the owner file.
	return 0
}

// watchLimit ends the watcher five minutes before Claude Code's enforced timeout cancels it.
const watchLimit = setup.WatchTimeout - 5*time.Minute

func watchEnabled() bool { return store.CurrentOptions().Wake && store.Enabled() }
func shorterDuration(key, suffix string, limit time.Duration) time.Duration {
	d, err := time.ParseDuration(os.Getenv(key) + suffix)
	if err == nil && d > 0 && d < limit {
		return d
	}
	return limit
}
