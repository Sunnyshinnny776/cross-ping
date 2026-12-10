package attach

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestWindowsFileRoundTrip(t *testing.T) {
	e := testenv.New(t)
	work := t.TempDir()
	name := "交接 notes.bin"
	original := []byte{0, 255, 3, 0, 128}
	src := filepath.Join(work, name)
	if err := os.WriteFile(src, original, 0600); err != nil {
		t.Fatal(err)
	}
	req := SnapshotRequest{MessageID: "mwindows", SenderSession: "owner", SenderCwd: work, Paths: []string{name}}
	files, err := Snapshot(req)
	if err != nil || len(files) != 1 {
		t.Fatalf("snapshot: %v %v", files, err)
	}
	if err = os.WriteFile(src, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Snapshot(req); err == nil {
		t.Fatal("replaced existing batch")
	}
	b, err := ReadSnapshot(req.MessageID, 0, files[0].Path, MaxBytes)
	if err != nil || !bytes.Equal(b, original) {
		t.Fatalf("snapshot bytes %x: %v", b, err)
	}
	id := "s" + strings.Repeat("a", 40)
	fetch := func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(original)), nil }
	manifest := []Download{{ID: "F1", Name: name, Size: int64(len(original))}}
	in, err := SaveDownloads("2026-12-04", id, manifest, fetch)
	if err != nil || len(in) != 1 {
		t.Fatalf("download: %v %v", in, err)
	}
	expected := filepath.Join(e.CrossPingHome, "var", "attachments", "2026-12-04", id, "F1", name)
	if in[0] != expected {
		t.Fatalf("unexpected saved path %q", in[0])
	}
	if _, err = SaveDownloads("2026-12-04", id, manifest, fetch); err != nil {
		t.Fatalf("replay: %v", err)
	}
	other := func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader([]byte("other"))), nil }
	if _, err = SaveDownloads("2026-12-04", id, manifest, other); err == nil {
		t.Fatal("accepted different bytes on replay")
	}
	req.MessageID = "mforward"
	req.Paths = in
	req.ReceivedBy = func(mid string) (string, []string, bool, error) { return "owner", in, mid == id, nil }
	req.SenderSession = "other"
	if _, err = Snapshot(req); err == nil {
		t.Fatal("wrong recipient could forward")
	}
	req.SenderSession = "owner"
	if _, err = Snapshot(req); err != nil {
		t.Fatalf("owner forwarding: %v", err)
	}
	Prune(time.Now().Add(72*time.Hour).UnixMilli(), func(mid string) bool { return mid == id })
	if _, err = os.Stat(files[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot was not pruned: %v", err)
	}
	if _, err = os.Stat(in[0]); err != nil {
		t.Fatal("receipt-protected download was pruned", err)
	}
	Prune(time.Now().Add(72*time.Hour).UnixMilli(), func(string) bool { return false })
	if _, err = os.Stat(in[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("download was not pruned: %v", err)
	}
}

func TestWindowsFileScopesAndRollback(t *testing.T) {
	e := testenv.New(t)
	work, external := t.TempDir(), t.TempDir()
	p := filepath.Join(external, "outside.bin")
	if err := os.WriteFile(p, []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	req := SnapshotRequest{MessageID: "mtest", SenderSession: "test", SenderCwd: work, Paths: []string{p}}
	if _, err := Snapshot(req); err == nil {
		t.Fatal("cwd accepted an external source")
	}
	req.Source = "external"
	if _, err := Snapshot(req); err != nil {
		t.Fatal("external sharing:", err)
	}
	req.MessageID = "mrefused"
	hard := filepath.Join(work, "multiple.bin")
	if err := os.Link(p, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(req); err == nil {
		t.Fatal("accepted a file with multiple hard links")
	}
	if err := os.Remove(hard); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(e.CrossPingHome, "private.txt")
	if err := os.WriteFile(private, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	req.Paths = []string{p, private}
	if _, err := Snapshot(req); err == nil {
		t.Fatal("accepted a private file in an otherwise valid batch")
	}
	entries, err := os.ReadDir(filepath.Join(e.StateDir, "attachments"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "mtest" {
		t.Fatalf("partial snapshot: %v %v", entries, err)
	}
	input := []Download{{ID: "F1", Name: "a", Size: 1}, {ID: "F2", Name: "b", Size: 2}}
	inID := "s" + strings.Repeat("b", 40)
	_, err = SaveDownloads("2026-12-04", inID, input, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("a")), nil })
	if err == nil {
		t.Fatal("published a short download")
	}
	entries, err = os.ReadDir(filepath.Join(e.CrossPingHome, "var", "attachments", "2026-12-04"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial download: %v %v", entries, err)
	}
}

func TestWindowsManagedJunction(t *testing.T) {
	e := testenv.New(t)
	work := t.TempDir()
	src := filepath.Join(work, "note")
	if err := os.WriteFile(src, []byte("note"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/d", "/c", "mklink", "/J", "attachments", outside)
	cmd.Dir = e.StateDir
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, msg)
	}
	_, err := Snapshot(SnapshotRequest{MessageID: "mjunction", SenderSession: "test", SenderCwd: work, Paths: []string{src}})
	if err == nil {
		t.Fatal("used a redirected managed directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("junction destination changed: %v %v", entries, err)
	}
}
