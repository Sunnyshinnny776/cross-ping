package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// The macOS git stand-in is not started unless the selected developer directory has a git; then it
// runs, and otherwise the root is found without git.
func TestSystemGitWithoutDeveloperTools(t *testing.T) {
	e := testenv.New(t)
	log := filepath.Join(e.Root, "git.log")
	stub := filepath.Join(e.Bin, "git")
	writeFile(t, stub, "#!/bin/sh\necho run >> '"+log+"'\necho /from-git\n", 0o700)
	t.Setenv("PATH", e.Bin)
	real, err := filepath.EvalSymlinks(stub)
	if err != nil {
		t.Fatal(err)
	}
	savedGit, savedSelect := systemGit, xcodeSelect
	t.Cleanup(func() { systemGit, xcodeSelect = savedGit, savedSelect })
	systemGit = real

	empty := filepath.Join(e.Root, "dev-empty")
	mustMkdir(t, empty)
	full := filepath.Join(e.Root, "dev-full")
	writeFile(t, filepath.Join(full, "usr", "bin", "git"), "", 0o700)
	selector := func(name, body string) string {
		path := filepath.Join(e.Root, "select", name)
		writeFile(t, path, "#!/bin/sh\n"+body+"\n", 0o700)
		return path
	}
	repo := nativeRepo(t, filepath.FromSlash(canonicalPath(e.Root)))
	cases := []struct {
		name, selector, want string
		runs                 int
	}{
		{"none selected", selector("none", "echo 'xcode-select: error: unable to get active developer directory' >&2; exit 2"), filepath.ToSlash(repo), 0},
		{"no git there", selector("empty", "echo '"+empty+"'"), filepath.ToSlash(repo), 0},
		{"git there", selector("full", "echo '"+full+"'"), "/from-git", 1},
	}
	for _, c := range cases {
		os.Remove(log)
		xcodeSelect = c.selector
		got, err := RepoRoot(filepath.Join(repo, "pkg"))
		data, _ := os.ReadFile(log)
		if runs := strings.Count(string(data), "run\n"); err != nil || got != c.want || runs != c.runs {
			t.Errorf("%s: RepoRoot = %q, %v, git runs %d; want %q, %d", c.name, got, err, runs, c.want, c.runs)
		}
	}
}
