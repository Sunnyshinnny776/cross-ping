package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestMain(m *testing.M) {
	switch os.Getenv("STORE_HELPER") {
	case "hold-lock":
		holdLock(os.Getenv("STORE_HELPER_LOCK"))
		return
	case "claim-and-hang":
		claimAndHang(os.Getenv("STORE_HELPER_LOCK"))
		return
	}
	os.Exit(m.Run())
}

func TestValidSessionID(t *testing.T) {
	for _, id := range []string{"11111111-aaaa-4bbb-8ccc-000000000001", "a", "A.b_c-1", strings.Repeat("x", 128)} {
		if !ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "..", ".", "...", "../../evil", "a/b", `a\b`, "a b", strings.Repeat("x", 129), "é"} {
		if ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = true", id)
		}
	}
}

func TestMessageIDs(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := NewMessageID()
		if !ValidMessageID(id) || !strings.HasPrefix(id, "m") {
			t.Fatalf("NewMessageID() = %q is not a valid local ID", id)
		}
		if seen[id] {
			t.Fatalf("NewMessageID() repeated %q", id)
		}
		seen[id] = true
	}
	valid := []string{"m1", "m" + strings.Repeat("z", 64), "s" + strings.Repeat("0a", 20)}
	invalid := []string{"", "m", "m-1", "mA1", "m" + strings.Repeat("z", 65), "s" + strings.Repeat("a", 39),
		"s" + strings.Repeat("a", 41), "s" + strings.Repeat("A", 40), "x123", "../m1"}
	for _, id := range valid {
		if !ValidMessageID(id) {
			t.Errorf("ValidMessageID(%q) = false", id)
		}
	}
	for _, id := range invalid {
		if ValidMessageID(id) {
			t.Errorf("ValidMessageID(%q) = true", id)
		}
	}
}

func TestWriteAndReadJSON(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "record.json")
	value := map[string]any{"name": "a<b>&c", "n": 1}
	if err := WriteJSON(path, value); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"n\": 1,\n  \"name\": \"a<b>&c\"\n}\n"; string(data) != want {
		t.Errorf("content = %q, want %q", data, want)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", info.Mode().Perm())
		}
	}
	var back map[string]any
	if !ReadJSON(path, &back) || back["name"] != "a<b>&c" {
		t.Errorf("ReadJSON = %v", back)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(e.Root, "*.tmp")); len(leftovers) != 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}

	for name, content := range map[string]string{"empty": "", "spaces": "  \n", "array": "[1]", "broken": "{\"a\":"} {
		bad := filepath.Join(e.Root, name+".json")
		if err := os.WriteFile(bad, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if ReadJSON(bad, &v) {
			t.Errorf("ReadJSON(%s) = true", name)
		}
		if state := readRecord(bad, &v); state != recordInvalid {
			t.Errorf("readRecord(%s) = %v, want invalid", name, state)
		}
	}
	var v map[string]any
	if ReadJSON(filepath.Join(e.Root, "missing.json"), &v) {
		t.Error("ReadJSON(missing) = true")
	}
	if state := readRecord(filepath.Join(e.Root, "missing.json"), &v); state != recordMissing {
		t.Errorf("readRecord(missing) = %v, want missing", state)
	}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		locked := filepath.Join(e.Root, "locked.json")
		if err := os.WriteFile(locked, []byte("{}"), 0o000); err != nil {
			t.Fatal(err)
		}
		if state := readRecord(locked, &v); state != recordError {
			t.Errorf("readRecord(unreadable) = %v, want error", state)
		}
	}
	if err := WriteJSON(filepath.Join(e.Root, "no-such-dir", "x.json"), value); err == nil {
		t.Error("WriteJSON into a missing directory should fail")
	}
}

// Concurrent writers and readers never see a partial document.
func TestWriteJSONIsAtomic(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "shared.json")
	big := strings.Repeat("x", 64*1024)
	if err := WriteJSON(path, map[string]string{"writer": "init", "pad": big}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if err := WriteJSON(path, map[string]string{"writer": fmt.Sprint(w, "-", i), "pad": big}); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	// Each failed read is classified by its underlying cause, so a Windows failure tells an open or
	// read error during the replacement apart from a missing, undecodable or incomplete document.
	var mu sync.Mutex
	reads, failures, first := 0, map[string]int{}, map[string]string{}
	fail := func(kind, detail string) {
		mu.Lock()
		defer mu.Unlock()
		if failures[kind]++; failures[kind] == 1 {
			first[kind] = detail
		}
	}
	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				var v map[string]string
				state, err := readRecordErr(path, &v)
				mu.Lock()
				reads++
				mu.Unlock()
				switch {
				case state == recordError:
					fail("open or read failed", describeError(err))
				case state == recordMissing:
					fail("missing during the replacement", "")
				case state == recordInvalid:
					fail("empty or not a JSON object", "")
				case v["pad"] != big || v["writer"] == "":
					fail("valid JSON with incomplete content", fmt.Sprintf("%d bytes of pad, writer %q", len(v["pad"]), v["writer"]))
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	readers.Wait()
	for kind, n := range failures {
		t.Errorf("%d of %d reads: %s %s", n, reads, kind, first[kind])
	}
}

// describeError names the operation and, when there is one, the system error number.
func describeError(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Sprintf("(%v; errno %d)", err, uintptr(errno))
	}
	return fmt.Sprintf("(%v)", err)
}

func TestLocks(t *testing.T) {
	testenv.New(t)
	lock, ok, err := TryLock("sessions")
	if err != nil || !ok {
		t.Fatalf("TryLock = %v, %v", ok, err)
	}
	if again, ok, err := TryLock("sessions"); err != nil || ok || again != nil {
		t.Fatalf("second TryLock in the same process = %v, %v; want busy", ok, err)
	}
	// A nested acquire never deadlocks: it fails when the wait expires, naming the cause.
	previous := lockAttempts
	lockAttempts = 5
	err = WithLock("sessions", func() error { return nil })
	lockAttempts = previous
	if err == nil || !strings.Contains(err.Error(), "which this process holds; a nested acquire of the same lock never succeeds") {
		t.Errorf("nested WithLock = %v", err)
	}
	dir, _ := subdir("locks")
	pid, err := os.ReadFile(filepath.Join(dir, "sessions.pid"))
	if err != nil || strings.TrimSpace(string(pid)) != fmt.Sprint(os.Getpid()) {
		t.Errorf("pid file = %q, %v", pid, err)
	}
	lock.Release()
	lock.Release() // idempotent
	if _, err := os.Stat(filepath.Join(dir, "sessions.lock")); err != nil {
		t.Errorf("lock file must survive release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sessions.pid")); !os.IsNotExist(err) {
		t.Errorf("pid file should be removed on release: %v", err)
	}

	ran := false
	if err := WithLock("sessions", func() error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("WithLock = %v, ran %v", err, ran)
	}
	for _, bad := range []string{"", "..", "a/b", "x y"} {
		if _, _, err := TryLock(bad); err == nil {
			t.Errorf("TryLock(%q) should fail", bad)
		}
	}
}

// Another process holds the lock; waiting times out after about 2 s, and killing the holder frees
// the lock.
func TestLockAcrossProcesses(t *testing.T) {
	e := testenv.New(t)
	helper := exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = e.Environ("STORE_HELPER=hold-lock", "STORE_HELPER_LOCK=inbox-x")
	stdout, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	defer helper.Process.Kill()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper did not lock: %q, %v", line, err)
	}

	if _, ok, err := TryLock("inbox-x"); err != nil || ok {
		t.Fatalf("TryLock while another process holds it = %v, %v", ok, err)
	}
	start := time.Now()
	err = WithLock("inbox-x", func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "Timed out waiting for the cross-ping lock inbox-x.") {
		t.Fatalf("WithLock = %v, want a timeout", err)
	}
	if elapsed := time.Since(start); elapsed < 1500*time.Millisecond || elapsed > 10*time.Second {
		t.Errorf("timeout after %v, want about 2 s", elapsed)
	}

	helper.Process.Kill()
	helper.Wait()
	lock, ok, err := TryLock("inbox-x")
	if err != nil || !ok {
		t.Fatalf("TryLock after the holder was killed = %v, %v", ok, err)
	}
	lock.Release()
}

// TryFileLock: absolute paths outside the state directory, same semantics as TryLock.
func TestTryFileLock(t *testing.T) {
	e := testenv.New(t)
	dir := filepath.Join(e.CrossPingHome, "var", "slack")
	if err := paths.Prepare(dir); err != nil { // private, as the product creates it
		t.Fatal(err)
	}
	path := filepath.Join(dir, "adapter.lock")
	lock, ok, err := TryFileLock(path)
	if err != nil || !ok {
		t.Fatalf("TryFileLock = %v, %v", ok, err)
	}
	if pid, err := os.ReadFile(filepath.Join(dir, "adapter.pid")); err != nil || strings.TrimSpace(string(pid)) != fmt.Sprint(os.Getpid()) {
		t.Errorf("pid file = %q, %v", pid, err)
	}
	if _, ok, err := TryFileLock(path); err != nil || ok {
		t.Errorf("second TryFileLock = %v, %v; want busy", ok, err)
	}
	lock.Release()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("lock file must survive release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "adapter.pid")); !os.IsNotExist(err) {
		t.Errorf("pid file should be removed: %v", err)
	}

	// TryLock("x") and TryFileLock(<state>/locks/x.lock) are the same lock.
	named, ok, err := TryLock("adapter")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	locks, _ := subdir("locks")
	if _, ok, err := TryFileLock(filepath.Join(locks, "adapter.lock")); err != nil || ok {
		t.Errorf("the same file through TryFileLock = %v, %v; want busy", ok, err)
	}
	named.Release()

	if _, _, err := TryFileLock("relative/adapter.lock"); err == nil {
		t.Error("a relative path should be refused")
	}
	if _, _, err := TryFileLock(filepath.Join(e.Root, "missing-dir", "x.lock")); err == nil {
		t.Error("a lock in a missing directory should fail")
	}
	other, ok, err := TryFileLock(filepath.Join(dir, "plain"))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plain.pid")); err != nil {
		t.Errorf("pid file for a path without .lock: %v", err)
	}
	other.Release()
}

func holdLock(name string) {
	if _, ok, err := TryLock(name); err != nil || !ok {
		fmt.Println("failed", ok, err)
		os.Exit(1)
	}
	fmt.Println("locked")
	time.Sleep(time.Minute)
}

// A waiter that opened the lock file before its holder deleted it notices that the path names
// another file once it gets the lock, and retries on the new file.
func TestLockFileReplaced(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "x.lock")
	holder, err := openLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if stale, err := lockOpened(holder, path); err != nil || stale {
		t.Fatalf("holder lock = %v, %v", stale, err)
	}
	waiter, err := openLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Close()
	if _, err := lockOpened(waiter, path); err != errLockBusy {
		t.Fatalf("waiter while held = %v, want busy", err)
	}
	// The holder deletes the file under the lock, then releases.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	unlockFile(holder)
	holder.Close()
	stale, err := lockOpened(waiter, path)
	if err != nil || !stale {
		t.Fatalf("waiter on the deleted file = stale %v, %v; want stale", stale, err)
	}
	unlockFile(waiter)

	// Through the public API the retry is transparent.
	testLock, ok, err := TryLock("watch-y")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	testLock.removeSessionFile()
	// A successor can publish diagnostics as soon as the name is reusable.
	// Hold an independent marker here to cover this ordering on all platforms.
	pid := filepath.Join(filepath.Dir(testLock.lock), "watch-y.pid")
	if err := os.WriteFile(pid, []byte("successor"), 0600); err != nil {
		t.Fatal(err)
	}
	testLock.Release()
	if data, err := os.ReadFile(pid); err != nil || string(data) != "successor" {
		t.Fatalf("release removed successor diagnostics: %q, %v", data, err)
	}
	again, ok, err := TryLock("watch-y")
	if err != nil || !ok {
		t.Fatalf("TryLock after the file was deleted = %v, %v", ok, err)
	}
	again.Release()
}

func TestJSONRoundTripOfRecords(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "receipt.json")
	in := Receipt{ID: "m1", From: Party{Session: "a", Name: "x"}, To: Party{Remote: true, PeerKey: "p", Name: "h/n"},
		CreatedAt: 1, Status: Pending, Transport: &Transport{Kind: TransportInbox}, UpdatedAt: 2}
	if err := WriteJSON(path, in); err != nil {
		t.Fatal(err)
	}
	var out Receipt
	if !ReadJSON(path, &out) {
		t.Fatal("ReadJSON failed")
	}
	a, _ := json.Marshal(in)
	b, _ := json.Marshal(out)
	if string(a) != string(b) {
		t.Errorf("round trip changed the receipt:\n%s\n%s", a, b)
	}
	if strings.Contains(string(a), "body") {
		t.Error("a receipt must not have a body field")
	}
}

// A stale diagnostic may point at another file. Acquiring and releasing the
// actual OS lock must leave that file intact.
func TestStaleLockDiagnostic(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "watch.lock")
	pid := filepath.Join(e.Root, "watch.pid")
	other := filepath.Join(e.Root, "other")
	if err := os.WriteFile(other, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, pid); err != nil {
		t.Fatal(err)
	}
	l, ok, err := TryFileLock(path)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	defer l.Release()
	if data, err := os.ReadFile(pid); err != nil || string(data) != fmt.Sprint(os.Getpid()) {
		t.Fatalf("diagnostic = %q, %v", data, err)
	}
	l.Release()
	if data, err := os.ReadFile(other); err != nil || string(data) != "old" {
		t.Fatalf("unrelated file = %q, %v", data, err)
	}
}

func TestLockFileIdentityAfterRename(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "name.lock")
	opened, err := openLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if err := os.Rename(path, filepath.Join(e.Root, "old.lock")); err != nil {
		t.Fatal(err)
	}
	replacement, err := openLockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	stale, err := lockOpened(opened, path)
	if err != nil {
		t.Fatal(err)
	}
	defer unlockFile(opened)
	if !stale {
		t.Fatal("accepted the replaced lock file")
	}
	if stale, err := lockOpened(replacement, path); stale || err != nil {
		t.Fatalf("lock on replacement = stale %v, %v", stale, err)
	}
	unlockFile(replacement)
}
