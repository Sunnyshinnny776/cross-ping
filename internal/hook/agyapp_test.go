package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// The Sidecar nudges only idle, live conversations of its own App host that have pending
// messages, once per batch, and backs off after failures.
func TestAgyAppWakeIdle(t *testing.T) {
	e := testenv.New(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	host := os.Getpid()
	pending := map[string]string{}
	saved := oldestPending
	oldestPending = func(id string) (string, bool) { m, ok := pending[id]; return m, ok }
	t.Cleanup(func() { oldestPending = saved })
	setWake := func(on bool) {
		t.Helper()
		if err := store.SetEnabled(true, store.Options{Wake: on, EditGuard: true}); err != nil {
			t.Fatal(err)
		}
	}
	setWake(true)
	register := func(id, provider, status string) {
		t.Helper()
		if _, err := store.Upsert(store.Registration{ID: id, Provider: provider, HostPID: host, Cwd: e.Root, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	register("idle", "agy", store.StatusIdle)
	register("busy", "agy", store.StatusBusy)
	register("quiet", "agy", store.StatusIdle)
	for _, id := range []string{"idle", "busy"} {
		pending[id] = "m1"
	}

	var sent []string
	result := error(nil)
	send := func(_ context.Context, id string) error { sent = append(sent, id); return result }
	attempts := map[string]wakeAttempt{}
	var log strings.Builder
	now := time.Unix(1000, 0)
	step := func(after time.Duration, want ...string) {
		t.Helper()
		now = now.Add(after)
		sent = nil
		wakeIdle(t.Context(), host, attempts, now, send, &log)
		if !slices.Equal(sent, want) {
			t.Fatalf("at +%v sent %v, want %v", now.Sub(time.Unix(1000, 0)), sent, want)
		}
	}
	step(0, "idle")
	step(time.Second) // accepted: the hook owns this batch
	pending["idle"] = "m2"
	step(0, "idle") // a new batch after the hook took the first one
	if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
		t.Fatal(err)
	}
	pending["idle"] = "m3"
	step(0) // --wake=off
	setWake(true)

	result = errors.New("refused")
	step(0, "idle")
	step(time.Second)           // within the 2s backoff
	step(2*time.Second, "idle") // backoff doubles to 4s
	step(3 * time.Second)
	step(2*time.Second, "idle")
	result = context.DeadlineExceeded
	pending["idle"] = "m4"
	step(0, "idle") // a timeout may have been accepted: wait a minute
	step(59 * time.Second)
	result = nil
	step(2*time.Second, "idle")

	delete(pending, "idle")
	step(0)
	if len(attempts) != 0 {
		t.Fatal("attempts kept for a conversation without pending messages", attempts)
	}
	pending["idle"] = "m4"
	step(0, "idle") // the same ID after the inbox emptied counts as a new batch

	// Another host's conversations are not this Sidecar's.
	sent = nil
	wakeIdle(t.Context(), host+1, map[string]wakeAttempt{}, now, send, &log)
	if len(sent) != 0 {
		t.Fatal(sent)
	}

	// One line per nudge: address, batch and outcome with the next retry.
	idle, _ := store.Read("idle")
	var outcomes []string
	for _, line := range strings.Split(strings.TrimSuffix(log.String(), "\n"), "\n") {
		_, rest, ok := strings.Cut(line, " wake "+idle.Address()+" batch ")
		if !ok {
			t.Fatalf("unexpected log line %q", line)
		}
		outcomes = append(outcomes, rest)
	}
	want := []string{"m1: accepted", "m2: accepted", "m3: failed: refused; retry in 2s", "m3: failed: refused; retry in 4s",
		"m3: failed: refused; retry in 8s", "m4: timed out; retry in 1m0s", "m4: accepted", "m4: accepted"}
	if !slices.Equal(outcomes, want) {
		t.Fatalf("log outcomes %q, want %q", outcomes, want)
	}
}

// With the real inbox: one nudge per batch, and a new one only after the hook has taken
// the first batch and another message arrives.
func TestAgyAppWakeInbox(t *testing.T) {
	e := testenv.New(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	if err := store.SetEnabled(true, store.Options{Wake: true, EditGuard: true}); err != nil {
		t.Fatal(err)
	}
	host := os.Getpid()
	to, err := store.Upsert(store.Registration{ID: "app-conversation", Provider: "agy", HostPID: host, Cwd: e.Root, Status: store.StatusIdle})
	if err != nil {
		t.Fatal(err)
	}
	deliver := func() {
		t.Helper()
		if _, err := core.Send(core.SendRequest{From: core.Party{Session: "a", Name: "sam", Provider: "claude"}, To: core.LocalParty(to), Body: "body", Summary: "topic"}); err != nil {
			t.Fatal(err)
		}
	}
	var sent int
	var log strings.Builder
	send := func(context.Context, string) error { sent++; return nil }
	attempts := map[string]wakeAttempt{}
	run := func(want int) {
		t.Helper()
		wakeIdle(t.Context(), host, attempts, time.Now(), send, &log)
		if sent != want {
			t.Fatalf("sent %d nudges, want %d", sent, want)
		}
	}
	run(0)
	deliver()
	run(1)
	deliver() // joins the batch already nudged
	run(1)
	claim, messages, err := store.ClaimInbox(to.Session)
	if err != nil || len(messages) != 2 {
		t.Fatal(len(messages), err)
	}
	if err := claim.Confirm("agy-hook"); err != nil {
		t.Fatal(err)
	}
	run(1)
	deliver()
	run(2)
	if strings.Count(log.String(), ": accepted\n") != 2 || strings.Contains(log.String(), "body") || strings.Contains(log.String(), "topic") {
		t.Fatalf("log %q", log.String())
	}
}

// agentapi gets the conversation and the fixed prompt; a failure reports its exit status
// and the first stderr line, cut to 200 characters.
func TestAgyAppSendWake(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("sh script stand-in")
	}
	args := filepath.Join(e.Root, "args")
	ok := testenv.Script(t, "", "agentapi", `printf '%s\n' "$@" > "`+args+`"`)
	if err := sendWake(t.Context(), ok, "conv-1"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(args); err != nil || string(data) != "send-message\nconv-1\n"+AgyAppWakePrompt+"\n" {
		t.Fatalf("%q %v", data, err)
	}
	long := strings.Repeat("é", 250)
	failing := testenv.Script(t, "", "agentapi", "echo '  "+long+"' >&2; echo second >&2; exit 3")
	err := sendWake(t.Context(), failing, "conv-1")
	if err == nil || err.Error() != "exit status 3: "+strings.Repeat("é", 200) {
		t.Fatalf("%v", err)
	}
	if agentAPITimeout < 30*time.Second {
		t.Fatalf("agentapi timeout %v is shorter than a busy App needs", agentAPITimeout)
	}
	defer func(saved time.Duration) { agentAPITimeout = saved }(agentAPITimeout)
	agentAPITimeout = 100 * time.Millisecond
	slow := testenv.Script(t, "", "agentapi", "exec sleep 5")
	if err := sendWake(t.Context(), slow, "conv-1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow agentapi: %v", err)
	}
}
