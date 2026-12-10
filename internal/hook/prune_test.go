//go:build darwin || linux

package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestSessionStartPrunesOrphanedAttachments(t *testing.T) {
	e := testenv.New(t)
	now := time.Now()
	old := now.Add(-49 * time.Hour)
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateReceipt(store.Receipt{ID: "mkept", Status: store.Delivered, CreatedAt: now.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	files := []struct {
		root, part string
		keep       bool
	}{
		{filepath.Join(e.StateDir, "attachments", "morphan"), "0", false},
		{filepath.Join(e.CrossPingHome, "var", "attachments", old.Format(time.DateOnly), "s"+strings.Repeat("a", 40)), "F1", false},
		{filepath.Join(e.StateDir, "attachments", "mkept"), "0", true},
	}
	for _, f := range files {
		dir := filepath.Join(f.root, f.part)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report.txt"), []byte("report"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f.root, old, old); err != nil {
			t.Fatal(err)
		}
	}
	afterSessionStart()
	for _, f := range files {
		_, err := os.Stat(filepath.Join(f.root, f.part, "report.txt"))
		if f.keep && err != nil || !f.keep && !os.IsNotExist(err) {
			t.Errorf("keep=%t %s: %v", f.keep, f.root, err)
		}
	}
}
