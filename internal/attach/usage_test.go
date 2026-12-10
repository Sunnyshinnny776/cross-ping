//go:build darwin || linux || windows

package attach

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestStorageUsageMissing(t *testing.T) {
	e := testenv.New(t)
	got, err := StorageUsage()
	if err != nil || got != (Usage{}) {
		t.Fatalf("empty usage = %+v, %v", got, err)
	}
	if _, err := os.Lstat(e.CrossPingHome); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home created or inaccessible: %v", err)
	}
}

func TestStorageUsageManagedPayloads(t *testing.T) {
	e := testenv.New(t)
	// Also exercise a state root outside the home.
	t.Setenv("CROSS_PING_STATE_DIR", filepath.Join(e.Root, "separate-state"))
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(work, "note")
	if err := os.WriteFile(source, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(SnapshotRequest{MessageID: "mnote", SenderSession: "s1", SenderCwd: work, Paths: []string{source}})
	if err != nil {
		t.Fatal(err)
	}
	id := "s" + strings.Repeat("f", 40)
	downloads, err := SaveDownloads("2026-12-05", id, []Download{{"F1", "note", 5}, {"F2", "empty", 0}}, func(id string) (io.ReadCloser, error) {
		data := ""
		if id == "F1" {
			data = "hello"
		}
		return io.NopCloser(strings.NewReader(data)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Workspace copies, metadata and malformed batch names are outside the two
	// private payload layouts.
	if _, err = SaveToWorkspace(work, id, downloads); err != nil {
		t.Fatal(err)
	}
	outbox := filepath.Dir(filepath.Dir(filepath.Dir(snap[0].Path)))
	other := filepath.Join(outbox, "unrelated", "0")
	if err = os.MkdirAll(other, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(other, "ignore"), []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(outbox, "metadata.json"), []byte("metadata"), 0600); err != nil {
		t.Fatal(err)
	}

	root, err := baseDir(outbox, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	partial, _, err := newStage(root, "mnew")
	if err != nil {
		t.Fatal(err)
	}
	defer partial.Close()
	slot, err := childDir(partial, "0", true)
	if err != nil {
		t.Fatal(err)
	}
	defer slot.Close()
	f, err := createFile(slot, "large")
	if err != nil {
		t.Fatal(err)
	}
	const size = 16 << 20
	err = f.Truncate(size)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	got, err := StorageUsage()
	if err != nil || got != (Usage{Bytes: size + 10, Files: 4}) {
		t.Fatalf("managed usage = %+v, %v", got, err)
	}
}

func TestStorageUsageRejectsAmbiguousSlot(t *testing.T) {
	testenv.New(t)
	id := "s" + strings.Repeat("c", 40)
	files, err := SaveDownloads("2026-12-05", id, []Download{{"F1", "note", 5}}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("hello")), nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(files[0]), "unexpected"), []byte("untracked"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := StorageUsage(); err == nil || got != (Usage{}) {
		t.Fatalf("ambiguous managed slot reported %+v, %v", got, err)
	}
}
