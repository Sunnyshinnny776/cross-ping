package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestPatternMatches(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"src/**/*.ts", "src/a.ts", true},
		{"src/**/*.ts", "src/x/y.ts", true},
		{"src/**/*.ts", "srcx/a.ts", false},
		{"src/api", "src/api/user.ts", true},
		{"src/api", "src/api", true},
		{"src/api", "src/apix", false},
		{"a[1].ts", "a[1].ts", true},
		{"src/?.ts", "src/a.ts", true},
		{"src/?.ts", "src/a/b.ts", false},
		{"src/*.ts", "src/a/b.ts", false},
		{"**", "anything/at/all", true},
		{"src/a.b", "src/aXb", false},
	}
	for _, c := range cases {
		if got := PatternMatches(c.pattern, c.path); got != c.want {
			t.Errorf("PatternMatches(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestPatternsOverlap(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"src/api/**", "src/web/**", false},
		{"src/**/*.ts", "src/api/*", true},
		{"src/api/user.ts", "src/api/**", true},
		{"src/api", "src/**/*.ts", true},
		{"src", "src/api/x.ts", true},
		{"**", "anything/at/all", true},
		{"src/api", "src/apix/**", false},
		{"src/*.ts", "src/api", false},
		{"src/*.ts", "src/*.js", false},
		{"src/?.ts", "src/ab.ts", false},
		{"src/a.md", "src/**/*.ts", true}, // without a root it may be a directory
	}
	for _, c := range cases {
		for _, pair := range [][2]string{{c.a, c.b}, {c.b, c.a}} {
			if got := PatternsOverlap("", pair[0], pair[1]); got != c.want {
				t.Errorf("PatternsOverlap(%q, %q) = %v, want %v", pair[0], pair[1], got, c.want)
			}
		}
	}
	e := testenv.New(t)
	root := filepath.Join(e.Root, "overlap")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "a.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if PatternsOverlap(root, "src/a.md", "src/**/*.ts") {
		t.Error("a known regular file must not cover paths below it")
	}
	long := strings.Repeat("*?a", 100)
	if !PatternsOverlap("", long, long) {
		t.Error("a pattern overlaps itself")
	}
}

func TestNormalizePattern(t *testing.T) {
	cases := []struct {
		root, cwd, raw string
		want           string
		ok             bool
	}{
		{"/repo", "/repo/sub", "../x.ts", "x.ts", true},
		{"/repo", "/repo", "../outside.ts", "", false},
		{"/repo", "/repo", "/etc/passwd", "", false},
		{"/repo", "/repo", "/repo/src/", "src", true},
		{"/repo", "/repo/a", "..", "**", true},
		{"/repo", "/repo", "src/**", "src/**", true},
		{"/repo", "/repo", "   ", "", false},
		{"/repo", "/repo", " src/a.ts ", "src/a.ts", true},
		{"/repo", "/repo", strings.Repeat("a", 300), strings.Repeat("a", 300), true},
		{"/repo", "/repo", strings.Repeat("a", 301), "", false},
		{"/repo", "/repo", "/repox/a.ts", "", false},
		{"/repo", "/repo", "[id].ts", "[id].ts", true},
	}
	for _, c := range cases {
		got, ok := NormalizePattern(c.root, c.cwd, c.raw)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizePattern(%q, %q, %q) = %q, %v; want %q, %v", c.root, c.cwd, c.raw, got, ok, c.want, c.ok)
		}
	}
}

// A reservation is usually relative to a session, while the edit guard receives
// a native absolute filename. Both forms must agree, including for new files.
func TestNormalizePatternNativeRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	cwd := filepath.Join(root, "src")
	mustMkdir(t, cwd)
	if err := os.WriteFile(filepath.Join(cwd, "existing.go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	canonical := filepath.ToSlash(physical)
	if got := canonicalPath(root); got != canonical {
		t.Fatalf("canonicalPath(%q) = %q, want %q", root, got, canonical)
	}
	for _, path := range []string{"existing.go", "new.go", "nested/*.go"} {
		want := "src/" + path
		for _, raw := range []string{filepath.FromSlash(path), filepath.Join(cwd, filepath.FromSlash(path))} {
			if got, ok := NormalizePattern(canonical, cwd, raw); !ok || got != want {
				t.Errorf("NormalizePattern(%q) = %q, %v; want %q", raw, got, ok, want)
			}
		}
	}
	for _, outside := range []string{filepath.Join(base, "repo-other", "file"), filepath.FromSlash("../../outside")} {
		if got, ok := NormalizePattern(canonical, cwd, outside); ok {
			t.Errorf("outside path %q normalized to %q", outside, got)
		}
	}
}

func TestNormalizePatternThroughLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need extra privileges on Windows")
	}
	e := testenv.New(t)
	base := canonicalPath(e.Root)
	physical := filepath.Join(base, "links", "real")
	linked := filepath.Join(base, "links", "alias")
	mustMkdir(t, filepath.Join(physical, "src", "sub"))
	mustLink(t, physical, linked)
	mustLink(t, "src", filepath.Join(physical, "inner"))
	mustLink(t, "/etc", filepath.Join(physical, "escape"))
	mustLink(t, filepath.Join("src", "sub"), filepath.Join(physical, "deep"))

	cases := []struct {
		root, cwd, raw, want string
		ok                   bool
	}{
		{physical, linked, "src/new.ts", "src/new.ts", true},
		{physical, physical, filepath.Join(linked, "src/new.ts"), "src/new.ts", true},
		{physical, linked, filepath.Join(linked, "src/**"), "src/**", true},
		{linked, linked, "inner/new.ts", "src/new.ts", true},
		{physical, physical, "escape/passwd", "", false},
		{physical, physical, "deep/../a.ts", "src/a.ts", true},
		{physical, physical, "new/../src/a.ts", "src/a.ts", true},
	}
	for _, c := range cases {
		got, ok := NormalizePattern(c.root, c.cwd, c.raw)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizePattern(%q, %q, %q) = %q, %v; want %q, %v", c.root, c.cwd, c.raw, got, ok, c.want, c.ok)
		}
	}
	if root, err := RepoRoot(linked); err != nil || root != physical {
		t.Errorf("RepoRoot(non-git link) = %q, %v; want %q", root, err, physical)
	}
}

// Git repository, worktree, and a non-git directory.
func TestRepoRoot(t *testing.T) {
	e := testenv.New(t)
	e.UseGit(t)
	base := canonicalPath(e.Root)
	repo := filepath.Join(base, "repo")
	mustMkdir(t, filepath.Join(repo, "src", "deep"))
	git(t, repo, "init", "-q")
	git(t, repo, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x")
	if root, err := RepoRoot(filepath.Join(repo, "src", "deep")); err != nil || root != filepath.ToSlash(repo) {
		t.Errorf("RepoRoot(inside repo) = %q, %v; want %q", root, err, repo)
	}
	worktree := filepath.Join(base, "wt")
	git(t, repo, "worktree", "add", "-q", worktree)
	if root, err := RepoRoot(worktree); err != nil || root != filepath.ToSlash(worktree) {
		t.Errorf("RepoRoot(worktree) = %q, %v; want %q", root, err, worktree)
	}
	plain := filepath.Join(base, "plain")
	mustMkdir(t, plain)
	if root, err := RepoRoot(plain); err != nil || root != filepath.ToSlash(plain) {
		t.Errorf("RepoRoot(plain) = %q, %v", root, err)
	}
	if _, err := RepoRoot(""); err == nil {
		t.Error("RepoRoot(\"\") should fail")
	}
}

func TestEditedFiles(t *testing.T) {
	cases := []struct {
		input any
		want  []string
	}{
		{map[string]any{"file_path": "/repo/a.ts", "old_string": "x"}, []string{"/repo/a.ts"}},
		{map[string]any{"notebook_path": "/repo/n.ipynb"}, []string{"/repo/n.ipynb"}},
		{map[string]any{"input": "*** Begin Patch\n*** Update File: src/a.ts\n@@\n*** Add File: src/b.ts\n*** End Patch"}, []string{"src/a.ts", "src/b.ts"}},
		{"*** Delete File: /repo/c.ts\n*** Move to: /repo/d.ts", []string{"/repo/c.ts", "/repo/d.ts"}},
		{map[string]any{"command": "*** Add File: /a/b/c.ts\n+x"}, []string{"/a/b/c.ts"}},
		{map[string]any{"file_path": "/repo/guide.md", "content": "e.g.\n*** Update File: src/other.ts\n"}, []string{"/repo/guide.md"}},
		{map[string]any{"command": "*** Update File: x.ts\n*** Update File: x.ts"}, []string{"x.ts"}},
		{map[string]any{"other": 1}, nil},
	}
	for _, c := range cases {
		if got := EditedFiles(c.input); !reflect.DeepEqual(got, c.want) {
			t.Errorf("EditedFiles(%v) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestDescribe(t *testing.T) {
	holder := store.Session{Name: "frontend", Ref: "2a52f4"}
	r := Reservation{Pattern: "src/api/**", ExpiresAt: 10 * 60000, Reason: "refactor login"}
	if got, want := Describe(r, holder, 0), "src/api/**  ·  frontend [2a52f4]  ·  10 min left  ·  refactor login"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
	r.Reason = "  "
	if got, want := Describe(r, holder, 10*60000-1000), "src/api/**  ·  frontend [2a52f4]  ·  1 min left"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func mustLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}
