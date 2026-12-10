package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// findCodex locates the codex executable used for a delivery to target; tests replace it.
var findCodex = func(target store.Session) (string, error) {
	return proc.FindCodexFor(target.HostPID, target.HostStartedAt)
}

// defaultQueueTimeout bounds one `codex queue` call; CROSS_PING_QUEUE_TIMEOUT_SECONDS overrides it.
const defaultQueueTimeout = 30 * time.Second

var queuedRef = regexp.MustCompile(`Queued message (\S+) for thread`)

// queueOutcome is the result of one `codex queue` call.
type queueOutcome struct {
	ok     bool
	ref    string // the ref codex printed, when ok
	code   string // reason code when not ok
	reason string
}

// runCodexQueue runs `codex queue --thread <session> --message <text>` with the target's CODEX_HOME
// and without the Slack tokens.
func runCodexQueue(parent context.Context, target store.Session, text string) queueOutcome {
	missing := queueOutcome{code: store.ReasonCodexMissing, reason: "codex executable not found"}
	exe, err := findCodex(target)
	if err != nil {
		return missing
	}
	// A configured path (CROSS_PING_CODEX_BIN) is returned unchecked: a file that does not exist is
	// a missing codex, not a codex that ran and failed.
	if _, err := os.Stat(exe); errors.Is(err, fs.ErrNotExist) {
		return missing
	}
	if target.Home == "" {
		return queueOutcome{code: store.ReasonCodexHomeUnknown,
			reason: "The target Codex home is unknown; send input in that session to refresh its registration."}
	}
	ctx, cancel := context.WithTimeout(parent, queueTimeout())
	defer cancel()
	command := exec.CommandContext(ctx, exe, "queue", "--thread", target.Session, "--message", text)
	command.Env = queueEnvironment(target.Home)
	command.WaitDelay = time.Second // do not wait for children that keep the output pipes open
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The wake may have been submitted before the timeout; the message itself is in the inbox.
		return queueOutcome{code: store.ReasonCodexQueueTimeout, reason: "codex queue failed: timed out"}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return queueOutcome{code: store.ReasonCodexQueueFailed, reason: "codex wake canceled"}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return missing // removed between the check and the start
	}
	if err != nil {
		return queueOutcome{code: store.ReasonCodexQueueFailed, reason: "codex queue failed: " + failureDetail(err, stdout.String(), stderr.String())}
	}
	ref := ""
	if match := queuedRef.FindStringSubmatch(stdout.String()); match != nil {
		ref = match[1]
	}
	return queueOutcome{ok: true, ref: ref}
}

func queueTimeout() time.Duration {
	if value := os.Getenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS"); value != "" {
		if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 {
			return time.Duration(seconds * float64(time.Second))
		}
	}
	return defaultQueueTimeout
}

// envNamesFold: Windows environment names are case-insensitive, so Slack_Bot_Token is
// SLACK_BOT_TOKEN to codex.
var envNamesFold = runtime.GOOS == "windows"

// queueEnvironment is the sender's environment with CODEX_HOME set to the recipient's home: the
// queue belongs to the recipient. The Slack and Feishu credentials never reach codex.
func queueEnvironment(home string) []string {
	var environment []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if envNamesFold {
			name = strings.ToUpper(name)
		}
		switch name {
		case "CODEX_HOME", "SLACK_APP_TOKEN", "SLACK_BOT_TOKEN", "FEISHU_APP_ID", "FEISHU_APP_SECRET":
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "CODEX_HOME="+home)
}

// failureDetail is the last three lines of the output, or why codex could not run.
func failureDetail(err error, stdout, stderr string) string {
	combined := strings.TrimSpace(stderr + stdout)
	if combined != "" {
		lines := strings.Split(combined, "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		return strings.Join(lines, " ")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Sprintf("exit code %d", exit.ExitCode())
	}
	return "spawn failed"
}

// CodexWakePrompt is the wake prompt of a message without a summary and of earlier versions. A turn
// whose prompt IsCodexWakePrompt accepts, or an explicit check_inbox for it, claims with
// store.ClaimCodexWakeTurn, which clears the pending wake only for the exact prompt it submitted;
// every other read uses store.ClaimInbox and leaves the pending wake alone.
const CodexWakePrompt = store.LegacyCodexWakePrompt

// deliverCodex delivers to a local Codex session with wake on: the message and its receipt go to
// the session's inbox first, then `codex queue` submits only the wake prompt with the sender and
// the summary. Wakes are shared per session across processes: while one is being submitted or waits
// for its turn, later sends only queue their message. A submitted wake only marks the receipt
// wakeRequested; the message is delivered when a hook or check_inbox outputs it and confirms the
// claim. Failures, timeouts and repeated wakes all leave the one inbox copy in place.
func deliverCodex(ctx context.Context, m Message) (Receipt, error) {
	queued, err := enqueue(m, func(r *Receipt) {
		r.Status, r.Transport = store.Pending, &store.Transport{Kind: store.TransportInbox}
	})
	if err != nil || queued.Status != store.Pending {
		return queued, err // refused (undeliverable) or not recorded: nothing to wake
	}
	target, ok := store.Read(m.To.Session)
	if !ok || !store.Live(target) {
		// A wake queued for a closed Codex session would start a turn on its next resume; the inbox
		// copy is abandoned by the usual cleanup.
		return queued, nil
	}
	// The deadline covers the queue timeout, its 1 s wait delay and a margin for a slow start.
	text := CodexWakeText(m)
	generation, shared, err := store.BeginCodexWake(target, now()+(queueTimeout()+5*time.Second).Milliseconds(), m.ID, text)
	if err != nil {
		generation = "" // the marker couldn't be recorded: wake without sharing rather than not at all
	}
	if shared {
		store.UpdateReceipt(m.ID, func(r *Receipt) { r.WakeShared = true })
		return currentOr(m.ID, queued), nil
	}
	outcome := runCodexQueue(ctx, target, text)
	if generation != "" {
		store.FinishCodexWake(target.Session, generation, outcome.ok, outcome.ref)
	}
	// The message is already queued: a failure to record the wake must not report the send as
	// failed. Terminal receipts ignore the update, so a late result never undoes a delivery.
	store.UpdateReceipt(m.ID, func(r *Receipt) {
		if outcome.ok {
			r.WakeRequested, r.WakeRef = true, outcome.ref
		} else {
			r.ReasonCode, r.Reason = outcome.code, outcome.reason
		}
	})
	return currentOr(m.ID, queued), nil
}

// currentOr reads the receipt of id, or returns fallback when it can't be read.
func currentOr(id string, fallback Receipt) Receipt {
	if r, err := current(id); err == nil {
		return r
	}
	return fallback
}
