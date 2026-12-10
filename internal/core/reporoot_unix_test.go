//go:build !windows

package core

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A FIFO or device as a .git file, HEAD or commondir, directly or through a link, is refused at
// once and never read; a link to a regular .git file still counts.
func TestGitMetadataSpecialFiles(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("PATH", e.Bin)
	base := filepath.FromSlash(canonicalPath(e.Root))
	repo := nativeRepo(t, base)
	fifo := filepath.Join(base, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	tree := func(name string) string {
		dir := filepath.Join(base, name)
		mustMkdir(t, filepath.Join(dir, "x"))
		return dir
	}
	gitFileFIFO := tree("gitfile-fifo")
	if err := syscall.Mkfifo(filepath.Join(gitFileFIFO, ".git"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitFileLink := tree("gitfile-link")
	mustLink(t, fifo, filepath.Join(gitFileLink, ".git"))
	gitFileDevice := tree("gitfile-device")
	mustLink(t, "/dev/zero", filepath.Join(gitFileDevice, ".git"))
	headFIFO := tree("head-fifo")
	mustMkdir(t, filepath.Join(headFIFO, ".git", "objects"))
	mustMkdir(t, filepath.Join(headFIFO, ".git", "refs"))
	mustLink(t, fifo, filepath.Join(headFIFO, ".git", "HEAD"))
	commonFIFO := tree("commondir-fifo")
	makeGitDir(t, filepath.Join(commonFIFO, ".git"), "ref: refs/heads/main")
	mustLink(t, fifo, filepath.Join(commonFIFO, ".git", "commondir"))
	regular := tree("gitfile-regular-link")
	writeFile(t, filepath.Join(base, "gitfile"), "gitdir: "+filepath.ToSlash(filepath.Join(repo, ".git"))+"\n", 0o600)
	mustLink(t, filepath.Join(base, "gitfile"), filepath.Join(regular, ".git"))

	cases := []struct{ dir, want string }{
		{filepath.Join(gitFileFIFO, "x"), filepath.Join(gitFileFIFO, "x")},
		{filepath.Join(gitFileLink, "x"), filepath.Join(gitFileLink, "x")},
		{filepath.Join(gitFileDevice, "x"), filepath.Join(gitFileDevice, "x")},
		{filepath.Join(headFIFO, "x"), filepath.Join(headFIFO, "x")},
		{filepath.Join(commonFIFO, "x"), filepath.Join(commonFIFO, "x")},
		{filepath.Join(regular, "x"), regular},
	}
	for _, c := range cases {
		done := make(chan string, 1)
		go func() { root, _ := RepoRoot(c.dir); done <- root }()
		select {
		case got := <-done:
			if got != filepath.ToSlash(c.want) {
				t.Errorf("RepoRoot(%s) = %q, want %q", c.dir, got, filepath.ToSlash(c.want))
			}
		case <-time.After(5 * time.Second):
			// Unblock the reader so the test process can exit.
			if f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				f.Close()
			}
			t.Fatalf("RepoRoot(%s) blocked", c.dir)
		}
	}
}
