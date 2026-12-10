package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// makeGitDir lays out the minimum git accepts as a git directory, without running git.
func makeGitDir(t *testing.T, dir, head string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "HEAD"), head+"\n", 0o600)
	mustMkdir(t, filepath.Join(dir, "objects"))
	mustMkdir(t, filepath.Join(dir, "refs"))
}

// nativeRepo is base/repo with a .git directory and the subdirectories pkg/sub and docs.
func nativeRepo(t *testing.T, base string) string {
	t.Helper()
	repo := filepath.Join(base, "repo")
	makeGitDir(t, filepath.Join(repo, ".git"), "ref: refs/heads/main")
	mustMkdir(t, filepath.Join(repo, "pkg", "sub"))
	mustMkdir(t, filepath.Join(repo, "docs"))
	return repo
}

// Without git, the working tree is found from the files: a repository from any subdirectory, a
// linked worktree and a submodule through their .git files; a .git file that names no git
// directory, or arbitrary text, gives cwd; a .git directory that is not one is passed over.
func TestRepoRootWithoutGit(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("PATH", e.Bin)
	base := filepath.FromSlash(canonicalPath(e.Root))
	repo := nativeRepo(t, base)

	admin := filepath.Join(repo, ".git", "worktrees", "wt")
	writeFile(t, filepath.Join(admin, "HEAD"), strings.Repeat("ab", 20)+"\n", 0o600)
	writeFile(t, filepath.Join(admin, "commondir"), "../..\n", 0o600)
	worktree := filepath.Join(base, "wt")
	writeFile(t, filepath.Join(worktree, ".git"), "gitdir: "+filepath.ToSlash(admin)+"\n", 0o600)
	mustMkdir(t, filepath.Join(worktree, "src"))

	module := filepath.Join(repo, "mod")
	makeGitDir(t, filepath.Join(repo, ".git", "modules", "mod"), "ref: refs/heads/main")
	writeFile(t, filepath.Join(module, ".git"), "gitdir: ../.git/modules/mod\n", 0o600)
	mustMkdir(t, filepath.Join(module, "lib"))

	writeFile(t, filepath.Join(repo, "arbitrary", ".git"), "not a git file\n", 0o600)
	mustMkdir(t, filepath.Join(repo, "arbitrary", "x"))
	writeFile(t, filepath.Join(repo, "dangling", ".git"), "gitdir: ../.git/modules/missing\n", 0o600)
	mustMkdir(t, filepath.Join(repo, "dangling", "x"))
	mustMkdir(t, filepath.Join(repo, "empty", ".git"))
	mustMkdir(t, filepath.Join(repo, "empty", "x"))

	badHead := filepath.Join(base, "badhead")
	makeGitDir(t, filepath.Join(badHead, ".git"), "nonsense")
	mustMkdir(t, filepath.Join(badHead, "x"))
	plain := filepath.Join(base, "plain", "x")
	mustMkdir(t, plain)

	cases := []struct{ dir, want string }{
		{repo, repo},
		{filepath.Join(repo, "pkg", "sub"), repo},
		{filepath.Join(repo, "docs"), repo},
		{filepath.Join(worktree, "src"), worktree},
		{filepath.Join(module, "lib"), module},
		{filepath.Join(repo, "arbitrary", "x"), filepath.Join(repo, "arbitrary", "x")},
		{filepath.Join(repo, "dangling", "x"), filepath.Join(repo, "dangling", "x")},
		{filepath.Join(repo, "empty", "x"), repo},
		{filepath.Join(badHead, "x"), filepath.Join(badHead, "x")},
		{plain, plain},
	}
	for _, c := range cases {
		if got, err := RepoRoot(c.dir); err != nil || got != filepath.ToSlash(c.want) {
			t.Errorf("RepoRoot(%s) = %q, %v; want %q", c.dir, got, err, filepath.ToSlash(c.want))
		}
	}
}

// Without git, sessions in different directories of one repository share the root, so their
// reservations conflict and pause each other.
func TestReservationsAcrossDirectoriesWithoutGit(t *testing.T) {
	e, a, b := enabled(t)
	t.Setenv("PATH", e.Bin)
	repo := nativeRepo(t, filepath.FromSlash(canonicalPath(e.Root)))
	a.Cwd, b.Cwd = filepath.Join(repo, "pkg"), filepath.Join(repo, "docs")

	held := mustReserve(t, a, "sub", "", nil)
	if held.Root != filepath.ToSlash(repo) {
		t.Fatalf("root = %q, want %q", held.Root, filepath.ToSlash(repo))
	}
	if hits, _ := GuardHits(b.Session, b.Cwd, []string{"../pkg/sub/a.go"}); len(hits) != 1 {
		t.Errorf("an edit from another directory = %+v, want one hit", hits)
	}
	if r := mustReserve(t, b, filepath.Join(repo, "pkg", "sub"), "", nil); r.Root != held.Root || len(r.Conflicts) != 1 {
		t.Errorf("reserve from another directory = %+v", r)
	}
}

// On layouts git made, the root found without git is the one git reports.
func TestRepoRootWithoutGitMatchesGit(t *testing.T) {
	e := testenv.New(t)
	e.UseGit(t)
	base := filepath.FromSlash(canonicalPath(e.Root))
	repo := filepath.Join(base, "repo")
	mustMkdir(t, filepath.Join(repo, "src", "deep"))
	git(t, repo, "init", "-q")
	git(t, repo, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x")
	worktree := filepath.Join(base, "wt")
	git(t, repo, "worktree", "add", "-q", worktree)
	mustMkdir(t, filepath.Join(worktree, "src"))
	dirs := []string{filepath.Join(repo, "src", "deep"), filepath.Join(worktree, "src"), base}

	var withGit []string
	for _, dir := range dirs {
		root, err := RepoRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		withGit = append(withGit, root)
	}
	t.Setenv("PATH", e.Bin)
	for i, dir := range dirs {
		if got, _ := RepoRoot(dir); got != withGit[i] {
			t.Errorf("RepoRoot(%s) without git = %q, with git %q", dir, got, withGit[i])
		}
	}
}

// A git that runs and refuses the directory leaves the root at cwd, even when the files look like a
// repository.
func TestRepoRootGitRefuses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the refusing git is a sh script")
	}
	e := testenv.New(t)
	log := filepath.Join(e.Root, "git.log")
	writeFile(t, filepath.Join(e.Bin, "git"), "#!/bin/sh\necho run >> '"+log+"'\necho 'fatal: detected dubious ownership' >&2\nexit 128\n", 0o700)
	t.Setenv("PATH", e.Bin)
	repo := nativeRepo(t, filepath.FromSlash(canonicalPath(e.Root)))
	cwd := filepath.Join(repo, "pkg")
	if got, err := RepoRoot(cwd); err != nil || got != filepath.ToSlash(cwd) {
		t.Errorf("RepoRoot = %q, %v; want cwd %q", got, err, filepath.ToSlash(cwd))
	}
	if data, _ := os.ReadFile(log); string(data) != "run\n" {
		t.Errorf("git runs = %q, want one", data)
	}
}

// Git metadata is read only up to its bound. A .git file exactly at the bound, with trailing blank
// padding, still names its git directory; one byte more and HEAD over the bound are refused.
func TestGitMetadataBound(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("PATH", e.Bin)
	base := filepath.FromSlash(canonicalPath(e.Root))
	repo := nativeRepo(t, base)
	line := "gitdir: " + filepath.ToSlash(filepath.Join(repo, ".git"))
	pad := func(n int) string { return line + strings.Repeat("\n", n-len(line)) }
	for _, c := range []struct {
		name    string
		size    int
		matches bool
	}{{"at", maxGitMetadata, true}, {"over", maxGitMetadata + 1, false}} {
		tree := filepath.Join(base, c.name)
		writeFile(t, filepath.Join(tree, ".git"), pad(c.size), 0o600)
		want := tree
		if !c.matches {
			want = filepath.Join(tree, "x")
		}
		mustMkdir(t, filepath.Join(tree, "x"))
		if got, _ := RepoRoot(filepath.Join(tree, "x")); got != filepath.ToSlash(want) {
			t.Errorf(".git file of %d bytes: RepoRoot = %q, want %q", c.size, got, filepath.ToSlash(want))
		}
	}
	big := filepath.Join(base, "bighead")
	makeGitDir(t, filepath.Join(big, ".git"), "ref: refs/heads/main"+strings.Repeat(" ", maxGitMetadata))
	mustMkdir(t, filepath.Join(big, "x"))
	if got, _ := RepoRoot(filepath.Join(big, "x")); got != filepath.ToSlash(filepath.Join(big, "x")) {
		t.Errorf("HEAD over the bound: RepoRoot = %q", got)
	}
}
