package slack

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func configured(t *testing.T) layout {
	t.Helper()
	testenv.New(t)
	l, err := resolveLayout()
	if err != nil {
		t.Fatal(err)
	}
	if err = l.prepare(); err != nil {
		t.Fatal(err)
	}
	if err = store.WriteJSON(filepath.Join(l.home, "enabled.json"), struct{}{}); err != nil {
		t.Fatal(err)
	}
	if err = store.WriteJSON(filepath.Join(l.home, "slack.json"), config{Enabled: true, AppToken: "xapp-local", BotToken: "xoxb-local", Discovery: &Discovery{Channel: "C123"}}); err != nil {
		t.Fatal(err)
	}
	return l
}

// Invoked as a separate executable by TestWorkerLifecycle.
func TestWorkerProcess(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "worker-fixture" {
		return
	}
	testenv.RequireIsolated(t)
	l, err := resolveLayout()
	if err != nil {
		t.Fatal(err)
	}
	err = runWorker(t.Context(), l, func(ctx context.Context, w *worker) error {
		if err := w.phase(ctx, "connected", newUUID()); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWorkerLifecycle(t *testing.T) {
	l := configured(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var child *os.Process
	spawn := func(args []string, out io.Writer) (<-chan error, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerProcess$", "--", "worker-fixture")
		detach(cmd)
		cmd.Stdout, cmd.Stderr = out, out
		done, err := launchCmd(cmd)
		child = cmd.Process
		return done, err
	}
	defer func() {
		if child != nil {
			_ = child.Kill()
		}
	}()
	first, err := l.start(ctx, spawn)
	if err != nil {
		t.Fatal(err)
	}
	again, err := l.start(ctx, func([]string, io.Writer) (<-chan error, error) { t.Fatal("spawned duplicate worker"); return nil, nil })
	if err != nil || again.Instance != first.Instance {
		t.Fatalf("second start: %+v %v", again, err)
	}
	err = runWorker(ctx, l, func(context.Context, *worker) error { t.Fatal("duplicate foreground worker"); return nil })
	if !errors.Is(err, errRunning) {
		t.Fatalf("duplicate run: %v", err)
	}
	if err = l.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err = l.stop(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := l.status(ctx)
	if err != nil || st.Phase != "stopped" {
		t.Fatalf("after stop: %+v %v", st, err)
	}
	beforeKill, err := l.start(ctx, spawn)
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Kill(); err != nil {
		t.Fatal(err)
	}
	for {
		st, err = l.status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.Phase == "stopped" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	afterKill, err := l.start(ctx, spawn)
	if err != nil || afterKill.Instance == beforeKill.Instance {
		t.Fatalf("restart after kill: %+v %v", afterKill, err)
	}
	if err = l.stop(ctx); err != nil {
		t.Fatal(err)
	}
}

// holdInChild models an independent owner without taking the probing process's lock.
func holdInChild(t *testing.T, path string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockProcess$", "--", "lock-fixture", path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() { stdin.Close(); _ = cmd.Wait() })
	t.Cleanup(stop)
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if line != "ready\n" || err != nil {
		t.Fatalf("lock helper: %q %v", line, err)
	}
	return stop
}

func TestLockProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "lock-fixture" {
		return
	}
	testenv.RequireIsolated(t)
	path := args[len(args)-1]
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	lock, ok, err := store.TryFileLock(path)
	if err != nil || !ok {
		t.Fatal(err)
	}
	defer lock.Release()
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func TestWorkerWaitsForSweep(t *testing.T) {
	l := configured(t)
	release := holdInChild(t, filepath.Join(l.state, "locks", "adapter.lock"))
	go func() { time.Sleep(50 * time.Millisecond); release() }()
	err := runWorker(t.Context(), l, func(context.Context, *worker) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
}

func TestConfigRead(t *testing.T) {
	l := configured(t)
	file := filepath.Join(l.home, "slack.json")
	t.Setenv("SLACK_APP_TOKEN", "xapp-environment")
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-environment")
	if err := store.WriteJSON(file, map[string]any{"discovery": map[string]string{"channel": "G1"}, "bot_token": "xoxb-file"}); err != nil {
		t.Fatal(err)
	}
	got, err := readConfig(l.home)
	if err != nil || got.BotToken != "xoxb-file" || got.AppToken != "xapp-environment" {
		t.Fatal("independent fallback failed", err)
	}
	p := Peer{Name: "bot", BotID: "B1", UserID: "U1", Channel: "C1"}
	if err := store.WriteJSON(file, config{Agents: []Peer{p, p}}); err != nil {
		t.Fatal(err)
	}
	if _, err = readConfig(l.home); err == nil {
		t.Fatal("accepted duplicate peers")
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err = readConfig(l.home); err == nil || err.Error() != "Restrict slack.json to the current user." {
			t.Fatal("accepted readable config", err)
		}
	}
}

// SessionStart must stay quiet for a local-only installation. An explicitly
// disabled Slack adapter also needs no channel or credentials until it is requested.
func TestAutoStartDisabledSlack(t *testing.T) {
	l := configured(t)
	path := filepath.Join(l.home, "slack.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		spawned := make(chan struct{}, 1)
		autoStart(func([]string, io.Writer) (<-chan error, error) {
			spawned <- struct{}{}
			return nil, nil
		})
		select {
		case <-spawned:
			t.Error("scheduled a Slack process with auto-start off")
		default:
		}
		if err := RunAuto(t.Context()); err != nil {
			t.Errorf("disabled auto-start returned %v", err)
		}
	}
	check()
	if err := store.WriteJSON(path, map[string]bool{"enabled": false}); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := readConfig(l.home); err == nil {
		t.Error("manual startup accepted a configuration without a channel or peer")
	}
}

func TestHookReturnsBeforeWorkerStartup(t *testing.T) {
	configured(t)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		start := time.Now()
		autoStart(func(args []string, out io.Writer) (<-chan error, error) {
			if len(args) != 1 || args[0] != "slack-auto" {
				t.Errorf("unexpected helper: %v", args)
			}
			<-release
			return nil, nil
		})
		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Fatalf("hook budget: %v", elapsed)
		}
	})
}

func TestConcurrentStartsAndCommandStatus(t *testing.T) {
	l := configured(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = l.stop(stop)
	}()
	spawn := func(_ []string, out io.Writer) (<-chan error, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestWorkerProcess$", "--", "worker-fixture")
		detach(cmd)
		cmd.Stdout, cmd.Stderr = out, out
		return launchCmd(cmd)
	}
	type result struct {
		status AdapterStatus
		err    error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() { status, err := l.start(ctx, spawn); results <- result{status, err} }()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.status.Instance != second.status.Instance {
		t.Fatalf("did not converge: %+v %+v", first, second)
	}
	var out, diag strings.Builder
	if code := Command(ctx, []string{"status"}, &out, &diag); code != 0 || !strings.Contains(out.String(), "pid") {
		t.Fatalf("status: %d %q %q", code, out.String(), diag.String())
	}
	if code := Command(ctx, []string{"stop"}, &out, &diag); code != 0 {
		t.Fatalf("stop: %d %q", code, diag.String())
	}
	if code := Command(ctx, []string{"run", "config.json"}, &out, &diag); code != 2 {
		t.Fatalf("extra arg exit: %d", code)
	}
}
