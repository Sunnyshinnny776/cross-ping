//go:build darwin || linux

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

func TestDownloadBatchCommitAndReplay(t *testing.T) {
	e := testenv.New(t)
	const day = "2026-12-03"
	mid := "s" + strings.Repeat("a", 40)
	manifest := []Download{{"F1", "name.bin", 3}, {"F2", "name.bin", 2}}
	data := map[string]string{"F1": "abc", "F2": "x"}
	fetch := func(id string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(data[id])), nil }
	final := filepath.Join(e.CrossPingHome, "var", "attachments", day, mid)
	if paths, err := SaveDownloads(day, mid, manifest, fetch); err == nil || paths != nil {
		t.Fatal("published incomplete batch")
	}
	if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial archive visible", err)
	}
	data["F2"] = "xy"
	paths, err := SaveDownloads(day, mid, manifest, fetch)
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range manifest {
		if paths[i] != filepath.Join(final, file.ID, file.Name) {
			t.Fatal("unexpected path", paths[i])
		}
		st, err := os.Stat(paths[i])
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("not private", st, err)
		}
	}
	if _, err = SaveDownloads(day, mid, manifest, fetch); err != nil {
		t.Fatal("failed recovery", err)
	}
	if err = os.WriteFile(paths[1], []byte("zz"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = SaveDownloads(day, mid, manifest, fetch); err == nil {
		t.Fatal("size-only cache hit")
	}
}

func TestDownloadDirectoryLinksAndNames(t *testing.T) {
	e := testenv.New(t)
	root := filepath.Join(e.CrossPingHome, "var", "attachments")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	const day = "2026-12-03"
	if err := os.Symlink(outside, filepath.Join(root, day)); err != nil {
		t.Fatal(err)
	}
	mid := "s" + strings.Repeat("b", 40)
	fetch := func(string) (io.ReadCloser, error) { t.Fatal("started file transfer"); return nil, nil }
	if paths, err := SaveDownloads(day, mid, []Download{{"F1", "a", 1}}, fetch); err == nil || paths != nil {
		t.Fatal("used redirected destination")
	}
	children, err := os.ReadDir(outside)
	if err != nil || len(children) != 0 {
		t.Fatal(children, err)
	}
	for _, bad := range []string{"../a", "x\\y", "CON.txt", "clock:", ".", "..", "a.", "a ", "a\n", "COM¹.dat"} {
		if validName(bad) {
			t.Fatalf("accepted unsafe name %q", bad)
		}
	}
}

func TestDiscardDownloadsRemovesOnlyThatBatch(t *testing.T) {
	testenv.New(t)
	const day = "2026-12-03"
	save := func(id string) string {
		t.Helper()
		files, err := SaveDownloads(day, id, []Download{{"F1", "note", 5}}, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("hello")), nil })
		if err != nil {
			t.Fatal(err)
		}
		return files[0]
	}
	refused, kept := save("s"+strings.Repeat("1", 40)), save("s"+strings.Repeat("2", 40))
	DiscardDownloads(day, "../"+strings.Repeat("2", 40))
	DiscardDownloads("../x", "s"+strings.Repeat("2", 40))
	DiscardDownloads(day, "s"+strings.Repeat("1", 40))
	DiscardDownloads(day, "s"+strings.Repeat("1", 40)) // already gone
	if _, err := os.Stat(filepath.Dir(filepath.Dir(refused))); !os.IsNotExist(err) {
		t.Fatalf("refused batch kept: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("another batch removed: %v", err)
	}
}
