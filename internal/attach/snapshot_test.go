//go:build darwin || linux

package attach

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"golang.org/x/sys/unix"
)

func put(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestSnapshotScope(t *testing.T) {
	e := testenv.New(t)
	cwd := filepath.Join(e.Root, "work")
	inside := put(t, filepath.Join(cwd, "note.txt"), "original")
	outside := put(t, filepath.Join(e.Root, "work-extra", "external.txt"), "other")
	link := filepath.Join(cwd, "alias")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	insideLink := filepath.Join(cwd, "in.txt")
	if err := os.Symlink(inside, insideLink); err != nil {
		t.Fatal(err)
	}
	private := put(t, filepath.Join(e.CrossPingHome, "slack.json"), "private")
	state := filepath.Join(e.Root, "state-override")
	t.Setenv("CROSS_PING_STATE_DIR", state)
	stateFile := put(t, filepath.Join(state, "record.json"), "private state")
	for _, tc := range []struct{ name, mode, path, body, problem string }{
		{"relative", "cwd", "note.txt", "original", ""}, {"inside link", "cwd", "in.txt", "original", ""},
		{"outside", "cwd", outside, "", "share_files"}, {"outside link", "cwd", link, "", "share_files"},
		{"external allowed", "external", outside, "other", ""}, {"external requires absolute", "external", "note.txt", "", "absolute"},
		{"protected home cwd", "cwd", private, "", "cannot be shared"}, {"protected home external", "external", private, "", "cannot be shared"},
		{"protected state cwd", "cwd", stateFile, "", "cannot be shared"}, {"protected state external", "external", stateFile, "", "cannot be shared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := SnapshotRequest{MessageID: "mcase", SenderSession: "s1", SenderCwd: cwd, Source: tc.mode, Paths: []string{tc.path}}
			result, err := Snapshot(r)
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || result != nil {
					t.Fatalf("unexpected result: %v %v", result, err)
				}
				return
			}
			if err != nil || len(result) != 1 {
				t.Fatalf("snapshot: %v %v", result, err)
			}
			want := filepath.Join(state, "attachments", "mcase", "0", filepath.Base(tc.path))
			got, e := os.ReadFile(want)
			if e != nil || result[0].Path != want || string(got) != tc.body || result[0].Size != int64(len(tc.body)) {
				t.Fatalf("unexpected snapshot: %v %q %v", result, got, e)
			}
			if e = os.RemoveAll(filepath.Join(state, "attachments", "mcase")); e != nil {
				t.Fatal(e)
			}
		})
	}
	r := SnapshotRequest{MessageID: "mkeep", SenderSession: "s1", SenderCwd: cwd, Paths: []string{"note.txt"}}
	files, err := Snapshot(r)
	if err != nil {
		t.Fatal(err)
	}
	put(t, inside, "new bytes")
	if _, err = Snapshot(r); err == nil {
		t.Fatal("overwrote prior snapshot")
	}
	if got, e := os.ReadFile(files[0].Path); e != nil || string(got) != "original" {
		t.Fatal("lost immutable copy")
	}
}

func TestReceivedForwarding(t *testing.T) {
	e := testenv.New(t)
	id := "s" + strings.Repeat("a", 40)
	file := put(t, filepath.Join(e.CrossPingHome, "var", "attachments", "2026-12-03", id, "F1", "notes.txt"), "received")
	sibling := put(t, filepath.Join(filepath.Dir(file), "sibling.txt"), "unlisted")
	r := SnapshotRequest{MessageID: "mforward", SenderSession: "original", SenderCwd: e.Root, Paths: []string{file}}
	r.ReceivedBy = func(mid string) (string, []string, bool, error) {
		if mid != id {
			t.Fatalf("wrong receipt %s", mid)
		}
		return "original", []string{file}, true, nil
	}
	for _, tc := range []struct{ source, sender, path, fail string }{{"external", "original", file, "cannot be shared"}, {"cwd", "other", file, "original recipient"}, {"cwd", "original", sibling, "original recipient"}, {"cwd", "original", file, ""}} {
		r.Source, r.SenderSession, r.Paths = tc.source, tc.sender, []string{tc.path}
		_, err := Snapshot(r)
		if tc.fail == "" && err != nil || tc.fail != "" && (err == nil || !strings.Contains(err.Error(), tc.fail)) {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
	r.MessageID = "merror"
	r.ReceivedBy = func(string) (string, []string, bool, error) { return "", nil, false, errors.New("read failed") }
	if _, err := Snapshot(r); err == nil || err.Error() != "Could not read the attachment receipt." {
		t.Fatal(err)
	}
}

func TestSnapshotBatchLimitsAndRollback(t *testing.T) {
	e := testenv.New(t)
	cwd := t.TempDir()
	file := put(t, filepath.Join(cwd, "regular"), "ok")
	r := SnapshotRequest{MessageID: "mbatch", SenderSession: "sender", SenderCwd: cwd}
	fifo := filepath.Join(cwd, "pipe")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	multi := put(t, filepath.Join(cwd, "multiple"), "shared")
	if err := os.Link(multi, filepath.Join(cwd, "another")); err != nil {
		t.Fatal(err)
	}
	tooLarge := put(t, filepath.Join(cwd, "large"), "")
	if err := os.Truncate(tooLarge, MaxBytes); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{nil, {file, fifo}, {file, multi}, {file, tooLarge}, {file, cwd}, make([]string, 9)} {
		r.Paths = bad
		result, err := Snapshot(r)
		if err == nil || result != nil {
			t.Fatalf("accepted invalid batch: %v", bad)
		}
		if len(bad) == 2 && bad[1] == multi && !strings.Contains(err.Error(), "multiple hard links") {
			t.Fatalf("wrong link diagnostic: %v", err)
		}
		names, _ := os.ReadDir(filepath.Join(e.StateDir, "attachments"))
		if len(names) != 0 {
			t.Fatalf("partial batch left: %v", names)
		}
	}
	r.Paths = []string{tooLarge}
	if files, err := Snapshot(r); err != nil || files[0].Size != MaxBytes {
		t.Fatalf("exact limit: %v %v", files, err)
	}
	r.MessageID = "meight"
	r.Paths = make([]string, 8)
	for i := range r.Paths {
		r.Paths[i] = file
	}
	files, err := Snapshot(r)
	if err != nil || len(files) != 8 || files[0].Path == files[7].Path {
		t.Fatal(files, err)
	}
}

type mutateWriter struct {
	io.Writer
	change func()
}

func (w *mutateWriter) Write(data []byte) (int, error) {
	if w.change != nil {
		w.change()
		w.change = nil
	}
	return w.Writer.Write(data)
}

func TestChangedDuringCopy(t *testing.T) {
	testenv.New(t)
	path := put(t, filepath.Join(t.TempDir(), "input"), "same length")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := sourceStat(f, MaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	target, err := actualPath(f)
	if err != nil {
		t.Fatal(err)
	}
	w := &mutateWriter{Writer: new(bytes.Buffer), change: func() {
		put(t, path, "different!!")
		future := time.Now().Add(time.Minute)
		if err := os.Chtimes(path, future, future); err != nil {
			t.Fatal(err)
		}
	}}
	if err = copyStable(w, f, st, target); !errors.Is(err, errChanged) {
		t.Fatalf("accepted mutated source: %v", err)
	}
}

func TestPruneOnlyExpiredManagedBatches(t *testing.T) {
	e := testenv.New(t)
	root := filepath.Join(e.StateDir, "attachments")
	stamp := time.Now().Add(-49 * time.Hour)
	for _, id := range []string{"mold", "mlive", "unknown"} {
		put(t, filepath.Join(root, id, "0", "a"), id)
		if err := os.Chtimes(filepath.Join(root, id), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	foreign := t.TempDir()
	put(t, filepath.Join(foreign, "keep"), "safe")
	if err := os.Symlink(foreign, filepath.Join(root, "mlink")); err != nil {
		t.Fatal(err)
	}
	Prune(time.Now().UnixMilli(), func(id string) bool { return id == "mlive" })
	for _, p := range []string{filepath.Join(root, "mlive", "0", "a"), filepath.Join(root, "unknown", "0", "a"), filepath.Join(foreign, "keep"), filepath.Join(root, "mlink")} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "mold")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("managed orphan remained", err)
	}
}

func TestManagedSnapshotDirectoryCannotRedirect(t *testing.T) {
	e := testenv.New(t)
	cwd, elsewhere := t.TempDir(), t.TempDir()
	file := put(t, filepath.Join(cwd, "source"), "hello")
	if err := os.MkdirAll(e.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(e.StateDir, "attachments")); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(SnapshotRequest{MessageID: "mprivate", SenderSession: "session", SenderCwd: cwd, Paths: []string{file}}); err == nil {
		t.Fatal("used linked snapshot directory")
	}
	children, err := os.ReadDir(elsewhere)
	if err != nil || len(children) != 0 {
		t.Fatal(children, err)
	}
}

func TestSnapshotCheckFileRefusesBeforeCopy(t *testing.T) {
	e := testenv.New(t)
	cwd := t.TempDir()
	small := put(t, filepath.Join(cwd, "small"), "ok")
	big := put(t, filepath.Join(cwd, "big"), "too big")
	refused := errors.New("refused by the channel")
	var sizes []int64
	r := SnapshotRequest{MessageID: "mcheck", SenderSession: "sender", SenderCwd: cwd, Paths: []string{small, big},
		CheckFile: func(size int64) error {
			sizes = append(sizes, size)
			if size > 2 {
				return refused
			}
			return nil
		}}
	if files, err := Snapshot(r); err != refused || files != nil {
		t.Fatalf("Snapshot = %v, %v; want the callback's error unchanged", files, err)
	}
	if len(sizes) != 2 || sizes[0] != 2 || sizes[1] != 7 {
		t.Fatalf("checked sizes %v", sizes)
	}
	if names, _ := os.ReadDir(filepath.Join(e.StateDir, "attachments")); len(names) != 0 {
		t.Fatalf("refused batch left: %v", names)
	}
	// A protected file is refused by authorization before its size is checked.
	sizes = nil
	r.Paths = []string{filepath.Join(e.Home, "enabled.json")}
	put(t, r.Paths[0], "{}")
	if _, err := Snapshot(r); err == nil || err == refused || len(sizes) != 0 {
		t.Fatalf("protected file: %v, checked %v", err, sizes)
	}
}
