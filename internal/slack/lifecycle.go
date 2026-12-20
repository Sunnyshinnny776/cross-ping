package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

type AdapterStatus struct {
	Instance   string `json:"instance"`
	Connection string `json:"connection,omitempty"`
	StateDir   string `json:"stateDir"`
	PID        int    `json:"pid"`
	StartedAt  int64  `json:"startedAt"`
	Phase      string `json:"phase"`
	OwnsState  bool   `json:"ownsState"`
}

type layout struct{ home, state, dir string }

func resolveLayout() (layout, error) {
	home, err := paths.Home()
	if err != nil {
		return layout{}, err
	}
	state, err := paths.StateDir()
	if err != nil {
		return layout{}, err
	}
	return layout{home, state, filepath.Join(home, "var", "slack")}, nil
}
func (l layout) prepare() error {
	for _, dir := range []string{l.home, l.state, filepath.Dir(l.dir), l.dir} {
		if err := paths.Prepare(dir); err != nil {
			return err
		}
	}
	return nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func waitLock(ctx context.Context, try func() (*store.Lock, bool, error)) (*store.Lock, error) {
	for i := 0; i < 200; i++ {
		lock, ok, err := try()
		if err != nil || ok {
			return lock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	return nil, errors.New("Timed out waiting for the Slack worker lock.")
}

// Store locks reject same-process reacquisition. Serialize short publication
// transactions from the socket receiver, the roster publisher and local readers.
var publicationMu sync.Mutex

func (l layout) guard(ctx context.Context, fn func() error) error {
	publicationMu.Lock()
	defer publicationMu.Unlock()
	lock, err := waitLock(ctx, func() (*store.Lock, bool, error) { return store.TryFileLock(filepath.Join(l.dir, "directory.lock")) })
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

func (l layout) readStatus() (AdapterStatus, error) {
	lock, ok, err := store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
	if err != nil {
		return AdapterStatus{}, err
	}
	if ok {
		lock.Release()
		return AdapterStatus{Phase: "stopped"}, nil
	}
	var status AdapterStatus
	err = readJSON(filepath.Join(l.dir, "status.json"), &status)
	if err == nil && (!instanceID.MatchString(status.Instance) || status.PID <= 0) {
		err = errors.New("Invalid Slack adapter status.")
	}
	return status, err
}

func (l layout) status(ctx context.Context) (AdapterStatus, error) {
	if _, err := os.Stat(l.dir); errors.Is(err, os.ErrNotExist) {
		return AdapterStatus{Phase: "stopped"}, nil
	} else if err != nil {
		return AdapterStatus{}, err
	}
	var status AdapterStatus
	err := l.guard(ctx, func() error { var e error; status, e = l.readStatus(); return e })
	return status, err
}

func enabled(home string) bool {
	st, err := os.Stat(filepath.Join(home, "enabled.json"))
	return err == nil && st.Mode().IsRegular()
}

type worker struct {
	layout
	status AdapterStatus
	log    io.Writer
}

func (w *worker) phase(ctx context.Context, phase, connection string) error {
	return w.guard(ctx, func() error {
		w.status.Phase, w.status.Connection = phase, connection
		err := store.WriteJSON(filepath.Join(w.dir, "status.json"), w.status)
		if err == nil && w.log != nil {
			fmt.Fprintf(w.log, "%s %s\n", time.Now().UTC().Format(time.RFC3339), phase)
		}
		return err
	})
}

var errRunning = errors.New("The Slack adapter is already running.")

// stopInstance reads the stop request while the CLI may be replacing it.
func (l layout) stopInstance() (string, error) {
	b, err := store.ReadFile(filepath.Join(l.dir, "stop.json"))
	if err != nil {
		return "", err
	}
	var stop struct {
		Instance string `json:"instance"`
	}
	if err := json.Unmarshal(b, &stop); err != nil {
		return "", err
	}
	return stop.Instance, nil
}

func runWorker(ctx context.Context, l layout, serve func(context.Context, *worker) error) error {
	if !enabled(l.home) {
		return errors.New("Run cross-ping enable first.")
	}
	if err := l.prepare(); err != nil {
		return err
	}
	state, err := filepath.EvalSymlinks(l.state)
	if err != nil {
		return err
	}
	w := &worker{layout: l, status: AdapterStatus{Instance: newUUID(), StateDir: state, PID: os.Getpid(), StartedAt: time.Now().UnixMilli(), Phase: "starting"}}
	var owner *store.Lock
	err = l.guard(ctx, func() error {
		var ok bool
		var e error
		owner, ok, e = store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
		if e != nil {
			return e
		}
		if !ok {
			return errRunning
		}
		return store.WriteJSON(filepath.Join(l.dir, "status.json"), w.status)
	})
	if owner != nil {
		defer owner.Release()
	}
	if err != nil {
		return err
	}
	stateLock, err := waitLock(ctx, func() (*store.Lock, bool, error) { return store.TryLock("adapter") })
	if err != nil {
		return err
	}
	defer stateLock.Release()
	logFile, err := openRuntimeLog(l.dir)
	if err != nil {
		return err
	}
	defer logFile.Close()
	w.log = logFile
	w.status.OwnsState = true
	if err = w.phase(ctx, "starting", ""); err != nil {
		return err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan error, 1)
	instance := w.status.Instance
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			if !enabled(l.home) {
				cancel()
				stopped <- nil
				return
			}
			requested, e := l.stopInstance()
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				cancel()
				stopped <- e
				return
			}
			if requested == instance {
				cancel()
				stopped <- nil
				return
			}
			select {
			case <-run.Done():
				stopped <- nil
				return
			case <-tick.C:
			}
		}
	}()
	err = serve(run, w)
	cancel()
	if e := <-stopped; e != nil {
		return e
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

func openRuntimeLog(dir string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile("adapter.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY|nonblock, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !privateConfig(st) {
		f.Close()
		return nil, errors.New("Restrict adapter.log to the current user.")
	}
	return f, nil
}

type childLauncher func(args []string, stdout io.Writer) (<-chan error, error)

func launch(args []string, stdout io.Writer) (<-chan error, error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = stdout, stdout
	detach(cmd)
	return launchCmd(cmd)
}
func launchCmd(cmd *exec.Cmd) (<-chan error, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done, nil
}

func (l layout) start(ctx context.Context, spawn childLauncher) (AdapterStatus, error) {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := l.status(wait)
	if err != nil {
		return st, err
	}
	if st.OwnsState {
		return st, nil
	}
	if !enabled(l.home) {
		return st, errors.New("Run cross-ping enable first.")
	}
	if _, err = readConfig(l.home); err != nil {
		return st, err
	}
	if err = l.prepare(); err != nil {
		return st, err
	}
	logFile, err := openRuntimeLog(l.dir)
	if err != nil {
		return st, err
	}
	child, err := spawn([]string{"slack", "run"}, logFile)
	logFile.Close()
	if err != nil {
		return st, err
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err = l.status(wait)
		if err != nil || st.OwnsState {
			return st, err
		}
		select {
		case <-wait.Done():
			return st, errors.New("Timed out waiting for the Slack adapter to start.")
		case <-child:
			st, err = l.status(wait)
			if err == nil && st.Instance == "" {
				err = errors.New("Could not start the Slack adapter. Check adapter.log.")
			}
			if err != nil || st.OwnsState {
				return st, err
			}
			child = nil // another starting worker won the home lock
		case <-tick.C:
		}
	}
}

func (l layout) stop(ctx context.Context) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := l.status(wait)
	if err != nil || st.Instance == "" {
		return err
	}
	original := st.Instance
	err = l.guard(wait, func() error {
		current, e := l.readStatus()
		if e != nil || current.Instance != original {
			return e
		}
		return store.WriteJSON(filepath.Join(l.dir, "stop.json"), map[string]string{"instance": original})
	})
	if err != nil {
		return err
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		st, err = l.status(wait)
		if err != nil || st.Instance != original {
			return err
		}
		select {
		case <-wait.Done():
			return errors.New("Timed out waiting for the Slack adapter to stop.")
		case <-tick.C:
		}
	}
}

// Command implements the four user-facing "slack" subcommands.
func Command(ctx context.Context, args []string, out, diagnostics io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(diagnostics, "Usage: cross-ping slack <setup|start|stop|status|run>")
		return 2
	}
	l, err := resolveLayout()
	if err == nil {
		var st AdapterStatus
		switch args[0] {
		case "run":
			err = runAdapter(ctx, l, false)
		case "start":
			st, err = l.start(ctx, launch)
		case "stop":
			err = l.stop(ctx)
			st.Phase = "stopped"
		case "status":
			st, err = l.status(ctx)
		default:
			fmt.Fprintln(diagnostics, "Usage: cross-ping slack <setup|start|stop|status|run>")
			return 2
		}
		if err == nil && st.Phase != "" {
			if st.PID == 0 {
				fmt.Fprintln(out, st.Phase)
			} else {
				fmt.Fprintf(out, "%s (pid %d)\n", st.Phase, st.PID)
			}
		}
	}
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	return 0
}

// AutoStart is called by the provider hook. Only the detached child reads Slack credentials.
func AutoStart() { autoStart(launch) }

func autoStart(spawn childLauncher) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		l, err := resolveLayout()
		if err == nil && enabled(l.home) && autoStartEnabled(l.home) {
			_, _ = spawn([]string{"slack-auto"}, nil)
		}
	}()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
	}
}

func RunAuto(ctx context.Context) error {
	l, err := resolveLayout()
	if err != nil {
		return err
	}
	err = runAdapter(ctx, l, true)
	if err != nil && enabled(l.home) && l.prepare() == nil {
		if logFile, openErr := openRuntimeLog(l.dir); openErr == nil {
			fmt.Fprintln(logFile, err)
			logFile.Close()
		}
	}
	return err
}

// CleanupEvents removes the disabled adapter's staging journal only after both
// lifetime locks prove no worker can still be writing to this state.
func CleanupEvents(ctx context.Context) error {
	l, err := resolveLayout()
	if err != nil {
		return err
	}
	if enabled(l.home) {
		return errors.New("Disable cross-ping before clearing Slack events.")
	}
	events := filepath.Join(l.state, "slack-events")
	uploads := filepath.Join(l.state, "slack-uploads")
	if _, err = os.Lstat(events); errors.Is(err, os.ErrNotExist) {
		if _, e := os.Lstat(uploads); errors.Is(e, os.ErrNotExist) {
			return nil
		} else if e != nil {
			return e
		}
	} else if err != nil {
		return err
	}
	if err = l.prepare(); err != nil {
		return err
	}
	return l.guard(ctx, func() error {
		homeLock, ok, err := store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
		if err != nil {
			return err
		}
		if !ok {
			return errRunning
		}
		defer homeLock.Release()
		stateLock, err := waitLock(ctx, func() (*store.Lock, bool, error) { return store.TryLock("adapter") })
		if err != nil {
			return err
		}
		defer stateLock.Release()
		if enabled(l.home) {
			return errors.New("Disable cross-ping before clearing Slack events.")
		}
		return errors.Join(os.RemoveAll(events), os.RemoveAll(uploads))
	})
}

// Stop requests shutdown of the current worker generation for global disable.
func Stop(ctx context.Context) error {
	l, err := resolveLayout()
	if err != nil {
		return err
	}
	return l.stop(ctx)
}
