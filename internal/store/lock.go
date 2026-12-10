package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Lock is a held lock.
type Lock struct {
	label string // lock name, or the path for TryFileLock
	file  *os.File
	lock  string // the locked file
	pid   string // its PID diagnostics file
}

var lockNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// Locks held by this process, by lock file path. Another goroutine's attempt sees the lock as busy
// and WithLock waits for it like for another process; a nested acquire by the holder itself fails
// when the wait expires, with an error naming that cause, instead of deadlocking.
var (
	heldMu sync.Mutex
	held   = map[string]bool{}
)

// Lock waiting: every 10 ms, at most 200 times.
var (
	lockAttempts = 200
	lockInterval = 10 * time.Millisecond
)

// errLockBusy reports that another holder has the lock.
var errLockBusy = errors.New("lock busy")

// TryLock acquires the state-directory lock name, locks/<name>.lock, without waiting. ok is false
// when another holder — another process or another goroutine of this one — has it.
func TryLock(name string) (lock *Lock, ok bool, err error) {
	if !lockNamePattern.MatchString(name) || strings.Trim(name, ".") == "" {
		return nil, false, fmt.Errorf("invalid lock name %q", name)
	}
	dir, err := subdir("locks")
	if err != nil {
		return nil, false, err
	}
	return acquire(filepath.Join(dir, name+".lock"), filepath.Join(dir, name+".pid"), name)
}

// TryFileLock acquires a lock on the file at the absolute path, with the same semantics as
// TryLock but outside the state directory, for locks such as the Slack adapter's home lock. The
// file is created if needed; its directory must exist. The PID diagnostics file is the path with
// ".lock" replaced by ".pid" (or ".pid" appended).
func TryFileLock(path string) (lock *Lock, ok bool, err error) {
	if !filepath.IsAbs(path) {
		return nil, false, fmt.Errorf("lock path %q is not absolute", path)
	}
	path = filepath.Clean(path)
	return acquire(path, strings.TrimSuffix(path, ".lock")+".pid", path)
}

func acquire(path, pid, label string) (*Lock, bool, error) {
	heldMu.Lock()
	defer heldMu.Unlock()
	if held[path] {
		return nil, false, nil
	}
	l := &Lock{label: label, lock: path, pid: pid}
	// A holder may delete the lock file of a gone session; locking a deleted file is retried a few
	// times.
	for attempt := 0; attempt < 5; attempt++ {
		file, err := openLockFile(path)
		if errors.Is(err, errLockBusy) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, fmt.Errorf("couldn't open %s: %w", path, err)
		}
		stale, err := lockOpened(file, path)
		if errors.Is(err, errLockBusy) {
			file.Close()
			return nil, false, nil
		}
		if err != nil {
			file.Close()
			return nil, false, fmt.Errorf("couldn't lock %s: %w", path, err)
		}
		if stale {
			unlockFile(file)
			file.Close()
			continue
		}
		l.file = file
		held[path] = true
		// Diagnostics only; a failure here does not affect the lock.
		// A crash can leave a PID file behind. Replace its directory entry
		// without writing through an existing link.
		if removeFile(pid) == nil {
			if diag, err := os.OpenFile(pid, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
				_, _ = diag.WriteString(strconv.Itoa(os.Getpid()))
				_ = diag.Close()
			}
		}
		return l, true, nil
	}
	return nil, false, fmt.Errorf("couldn't lock %s: it keeps being replaced", path)
}

// lockOpened takes the OS lock on file, opened from path, without waiting. stale is true when, once
// locked, path no longer names file (another holder deleted it); the caller must then release and
// retry. It returns errLockBusy when another holder has the lock.
func lockOpened(file *os.File, path string) (stale bool, err error) {
	if err := lockFile(file); err != nil {
		return false, err
	}
	same, err := sameFile(file, path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		unlockFile(file)
		return false, err
	}
	return !same, nil
}

// WithLock waits for lock name and runs fn while holding it.
func WithLock(name string, fn func() error) error {
	lock, err := waitLock(name)
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

func waitLock(name string) (*Lock, error) {
	for attempt := 0; attempt < lockAttempts; attempt++ {
		lock, ok, err := TryLock(name)
		if err != nil {
			return nil, err
		}
		if ok {
			return lock, nil
		}
		time.Sleep(lockInterval)
	}
	if heldHere(name) {
		return nil, fmt.Errorf("Timed out waiting for the cross-ping lock %s, which this process holds; a nested acquire of the same lock never succeeds.", name)
	}
	return nil, fmt.Errorf("Timed out waiting for the cross-ping lock %s.", name)
}

func heldHere(name string) bool {
	dir, err := subdir("locks")
	if err != nil {
		return false
	}
	heldMu.Lock()
	defer heldMu.Unlock()
	return held[filepath.Join(dir, name+".lock")]
}

// removeSessionFile discards a gone session's lock while it is still held. It clears the diagnostic
// before retiring the name, so Release cannot delete a successor's PID.
func (l *Lock) removeSessionFile() {
	removeFile(l.pid)
	l.pid = ""
	removeFile(l.lock)
}

// Release releases the lock; it is safe to call more than once.
func (l *Lock) Release() {
	if l == nil {
		return
	}
	heldMu.Lock()
	defer heldMu.Unlock()
	if l.file == nil {
		return
	}
	if l.pid != "" {
		os.Remove(l.pid)
	}
	unlockFile(l.file)
	l.file.Close()
	l.file = nil
	delete(held, l.lock)
}
