//go:build darwin && crossping_test

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type watchSession struct {
	t    *testing.T
	env  *testenv.Env
	home string
	host *exec.Cmd
}

func newWatchSession(t *testing.T) *watchSession {
	t.Helper()
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	t.Setenv("CROSS_PING_POLL_MS", "5")
	t.Setenv("CROSS_PING_WATCH_SECONDS", "3")
	if rc, _, d := invoke(t, "", "enable"); rc != 0 {
		t.Fatal(d)
	}
	host := testenv.StartHost(t, e, "claude")
	pid := host.Process.Pid
	if !testenv.Eventually(time.Second, func() bool { a, ok := proc.Arguments(pid); return ok && proc.MatchesProvider("claude", a) }) {
		t.Fatal("host not ready")
	}
	t.Setenv("CROSS_PING_AGENT", "claude:"+strconv.Itoa(pid))
	home, err := filepath.EvalSymlinks(e.ClaudeConfigDir)
	if err != nil {
		t.Fatal(err)
	}
	w := &watchSession{t, e, home, host}
	w.register()
	return w
}
func (w *watchSession) register() {
	w.t.Helper()
	if _, err := store.Upsert(store.Registration{ID: "thread", Provider: "claude", Home: w.home, HostPID: w.host.Process.Pid, Status: store.StatusIdle}); err != nil {
		w.t.Fatal(err)
	}
}
func (w *watchSession) send(body string) string {
	w.t.Helper()
	s, _ := store.Read("thread")
	r, err := core.Send(core.SendRequest{From: core.Party{Session: "sender", Name: "peer"}, To: core.LocalParty(s), Body: body, Summary: "Watcher topic"})
	if err != nil || r.NoWake {
		w.t.Fatal(r, err)
	}
	return r.ID
}
func (w *watchSession) watch(ctx context.Context, event string, output io.Writer) int {
	return Run(ctx, "test", []string{"watch", "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", w.home}, strings.NewReader(`{"session_id":"thread","hook_event_name":"`+event+`"}`), io.Discard, output)
}
func (w *watchSession) owner() string {
	var o struct{ Token string }
	store.ReadJSON(filepath.Join(w.env.StateDir, "locks", "watch-thread.owner"), &o)
	return o.Token
}
func (w *watchSession) receipt(id, status, kind string) {
	w.t.Helper()
	r, ok, err := store.ReadReceipt(id)
	if err != nil || !ok || r.Status != status || r.Transport == nil || r.Transport.Kind != kind {
		w.t.Fatal(id, r, err)
	}
}

type watchResult struct {
	code int
	text string
}

func (w *watchSession) start(event string) <-chan watchResult {
	ctx, cancel := context.WithCancel(w.t.Context())
	done := make(chan struct{})
	w.t.Cleanup(func() { cancel(); <-done })
	ch := make(chan watchResult, 1)
	go func() {
		defer close(done)
		var out bytes.Buffer
		rc := w.watch(ctx, event, &out)
		ch <- watchResult{rc, out.String()}
	}()
	return ch
}
func finished(t *testing.T, ch <-chan watchResult) watchResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not finish")
		return watchResult{}
	}
}

func TestWatcherTakeoverAndWake(t *testing.T) {
	w := newWatchSession(t)
	if err := store.RemoveSession("thread"); err != nil {
		t.Fatal(err)
	}
	old := w.start("SessionStart")
	w.register()
	if !testenv.Eventually(time.Second, func() bool { return w.owner() != "" }) {
		t.Fatal("startup watcher not armed")
	}
	prev := w.owner()
	next := w.start("Stop")
	if !testenv.Eventually(time.Second, func() bool { return w.owner() != "" && w.owner() != prev }) {
		t.Fatal("Stop did not supersede token")
	}
	if got := finished(t, old); got != (watchResult{}) {
		t.Fatal(got)
	}
	id := w.send("wake now")
	got := finished(t, next)
	if got.code != 2 || !strings.Contains(got.text, "id="+id) || !strings.HasPrefix(got.text, core.NoticeReminder) || strings.Contains(got.text, core.UserUpdateGuidance) || !strings.HasSuffix(got.text, "wake now\n") || !strings.Contains(got.text, "Watcher topic") || strings.Contains(got.text, "without a second receive notice") {
		t.Fatal(got)
	}
	w.receipt(id, store.Delivered, store.TransportClaudeRewake)
	if store.PendingCount("thread") != 0 {
		t.Fatal("confirmed mail remains")
	}
	lock, ok, err := store.TryLock("watch-thread")
	if err != nil || !ok {
		t.Fatal(err)
	}
	lock.Release()
}

type watchFlush struct {
	bytes.Buffer
	onFlush func() error
}

func (w *watchFlush) Flush() error { return w.onFlush() }

func TestWatcherPreservesClaim(t *testing.T) {
	for _, mode := range []string{"short write", "failed flush", "takeover during flush", "wake off during flush", "expiry during flush"} {
		t.Run(mode, func(t *testing.T) {
			w := newWatchSession(t)
			id := w.send("keep me")
			var output io.Writer = shortOutput{}
			flushed := false
			if mode != "short write" {
				if mode == "expiry during flush" {
					t.Setenv("CROSS_PING_WATCH_SECONDS", "0.1")
				}
				output = &watchFlush{onFlush: func() error {
					flushed = true
					w.receipt(id, store.Pending, store.TransportInbox)
					switch mode {
					case "failed flush":
						return errors.New("output lost")
					case "takeover during flush":
						_, err := store.ClaimWatcher("thread")
						return err
					case "wake off during flush":
						return store.SetEnabled(true, store.Options{})
					case "expiry during flush":
						time.Sleep(120 * time.Millisecond)
					}
					return nil
				}}
			}
			if rc := w.watch(t.Context(), "Stop", output); rc != 0 || (mode != "short write" && !flushed) {
				t.Fatal(rc)
			}
			w.receipt(id, store.Pending, store.TransportInbox)
			var hookOut, diag bytes.Buffer
			rc := Run(t.Context(), "test", []string{"hook", "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", w.home}, strings.NewReader(`{"session_id":"thread","hook_event_name":"UserPromptSubmit"}`), &hookOut, &diag)
			if rc != 0 || diag.Len() != 0 || !strings.Contains(hookOut.String(), id) {
				t.Fatal(rc, hookOut.String(), diag.String())
			}
			w.receipt(id, store.Delivered, store.TransportPromptInject)
		})
	}
}

func TestWatcherQuietExit(t *testing.T) {
	for _, reason := range []string{"deadline", "configure off", "disable", "host gone", "end session"} {
		t.Run(reason, func(t *testing.T) {
			w := newWatchSession(t)
			if reason == "deadline" {
				t.Setenv("CROSS_PING_WATCH_SECONDS", "0.08")
			}
			ch := w.start("Stop")
			if !testenv.Eventually(time.Second, func() bool { return w.owner() != "" }) {
				t.Fatal("no owner")
			}
			switch reason {
			case "configure off":
				if rc, _, d := invoke(t, "", "configure", "--wake=off"); rc != 0 {
					t.Fatal(d)
				}
			case "disable":
				if rc, _, d := invoke(t, "", "disable"); rc != 0 {
					t.Fatal(d)
				}
			case "host gone":
				if err := w.host.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				w.host.Wait()
			case "end session":
				if err := store.EndSession("thread"); err != nil {
					t.Fatal(err)
				}
			}
			if got := finished(t, ch); got != (watchResult{}) {
				t.Fatal(got)
			}
		})
	}
}

func TestWatcherRejectsWrongHostAndHome(t *testing.T) {
	w := newWatchSession(t)
	id := w.send("belongs to thread")
	old, err := store.ClaimWatcher("thread")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, dir, event string }{
		{"codex", w.home, "Stop"},
		{"claude", filepath.Join(w.env.Root, "another"), "Stop"},
		{"claude", w.home, "UserPromptSubmit"},
	} {
		t.Setenv("CROSS_PING_AGENT", tc.host+":"+strconv.Itoa(w.host.Process.Pid))
		var out, diag bytes.Buffer
		rc := Run(t.Context(), "test", []string{"watch", "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", tc.dir}, strings.NewReader(`{"session_id":"thread","hook_event_name":"`+tc.event+`"}`), &out, &diag)
		if rc != 0 || out.Len()+diag.Len() != 0 || !store.WatcherOwned("thread", old) {
			t.Fatal(tc, rc, out.String(), diag.String())
		}
		w.receipt(id, store.Pending, store.TransportInbox)
	}
}
