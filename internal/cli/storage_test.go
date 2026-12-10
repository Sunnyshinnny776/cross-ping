//go:build darwin || linux || windows

package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestPrivateAttachmentCommands(t *testing.T) {
	testenv.New(t)
	id := "s" + strings.Repeat("1", 40)
	now := time.Now()
	saved, err := attach.SaveDownloads(now.Format(time.DateOnly), id, []attach.Download{{ID: "F1", Name: "daily", Size: 4}}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("data")), nil })
	if err != nil {
		t.Fatal(err)
	}
	if code, out, msg := invoke(t, "", "STATUS"); code != 0 || !strings.Contains(out, "Private attachments: 4 B (files: 1)") {
		t.Fatalf("status %d %q %q", code, out, msg)
	}
	old := now.Add(-49 * time.Hour)
	if err = os.Chtimes(filepath.Dir(filepath.Dir(saved[0])), old, old); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"attachments"}, {"attachments", "prune", "other"}, {"attachments", "all"}} {
		if code, _, _ := invoke(t, "", args...); code != 2 {
			t.Fatalf("%q: got %d", args, code)
		}
	}
	if code, out, msg := invoke(t, "", "ATTACHMENTS", "PrUnE"); code != 0 || !strings.Contains(out, "decreased by 4 B") || !strings.Contains(out, "0 B (files: 0)") {
		t.Fatalf("prune %d %q %q", code, out, msg)
	}
	if _, err = os.Stat(saved[0]); !os.IsNotExist(err) {
		t.Fatal("expired file remains", err)
	}
}
