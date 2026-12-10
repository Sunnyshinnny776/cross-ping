//go:build darwin || linux || windows

package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Advance the same worker clock through fifteen days of intake, then leave the
// session idle. No new SessionStart, inbox read or operator command triggers pruning.
func TestStorageWorkerLongLivedWorkspace(t *testing.T) {
	testenv.New(t)
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	cwd, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runStorageChecks(context.Background(), ticks, func(err error) { t.Errorf("maintenance: %v", err) })
	}()
	defer func() { close(ticks); <-done }()
	advance := func(at time.Time) {
		ticks <- at
		// The second tick crosses the loop boundary after the first scan finishes.
		ticks <- at
	}
	var workingCopy string
	for day := 0; day < 15; day++ {
		at := start.AddDate(0, 0, day)
		id := fmt.Sprintf("s%040x", day+1)
		files, err := attach.SaveDownloads(at.Format(time.DateOnly), id, []attach.Download{{ID: "F1", Name: "notes.txt", Size: 5}}, func(string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("notes")), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Dir(filepath.Dir(files[0]))
		if err = os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
		if err = store.CreateReceipt(store.Receipt{ID: id, Status: store.Delivered, CreatedAt: at.UnixMilli(), Attachments: files}); err != nil {
			t.Fatal(err)
		}
		if day == 0 {
			copies, err := attach.SaveToWorkspace(cwd, id, files)
			if err != nil {
				t.Fatal(err)
			}
			workingCopy = copies[0]
			if err = os.WriteFile(workingCopy, []byte("user edits"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		advance(at)
		u, err := attach.StorageUsage()
		want := min(day+1, 3)
		if err != nil || u.Files != want || u.Bytes != int64(5*want) {
			t.Fatalf("day %d: usage %+v, want %d private files; %v", day, u, want, err)
		}
	}
	advance(start.AddDate(0, 0, 18))
	if u, err := attach.StorageUsage(); err != nil || u.Files != 0 || u.Bytes != 0 {
		t.Fatalf("idle cleanup: %+v %v", u, err)
	}
	if b, err := os.ReadFile(workingCopy); err != nil || string(b) != "user edits" {
		t.Fatalf("working copy: %q %v", b, err)
	}
}
