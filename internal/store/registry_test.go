package store

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// startHost starts a host process for provider (testenv.Host) and returns its PID once its
// arguments are readable; it is killed when t ends.
func startHost(t *testing.T, e *testenv.Env, provider string) int {
	t.Helper()
	pid := testenv.StartHost(t, e, provider).Process.Pid
	if !testenv.Eventually(time.Second, func() bool {
		argv, ok := proc.Arguments(pid)
		return ok && proc.MatchesProvider(provider, argv)
	}) {
		t.Fatalf("the %s host %d never became readable", provider, pid)
	}
	return pid
}

func setClock(t *testing.T, ms int64) {
	t.Helper()
	previous := now
	now = func() int64 { return ms }
	t.Cleanup(func() { now = previous })
}

func writeSession(t *testing.T, s Session) {
	t.Helper()
	path, err := sessionFile(s.Session)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(path, s); err != nil {
		t.Fatal(err)
	}
}

const (
	idA = "11111111-aaaa-4bbb-8ccc-000000000001"
	idB = "22222222-aaaa-4bbb-8ccc-000000000002"
	idC = "33333333-aaaa-4bbb-8ccc-000000000003"
)

var generated = regexp.MustCompile(`^claude\.my-project\.[a-z]+$`)

func TestUpsertRecord(t *testing.T) {
	e := testenv.New(t)
	pid := startHost(t, e, proc.ProviderClaude)
	cwd := filepath.Join(e.Root, "My Project")
	first, err := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, HostPID: pid, Cwd: cwd, Tty: "ttys003",
		Home: e.ClaudeConfigDir, Status: StatusIdle})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum([]byte(idA))
	if first.Ref != hex.EncodeToString(sum[:])[:6] || len(first.Ref) != 6 {
		t.Errorf("ref = %q", first.Ref)
	}
	if !generated.MatchString(first.Name) || first.NameSource != NameGenerated {
		t.Errorf("name = %q (%s)", first.Name, first.NameSource)
	}
	if first.HostPID != pid || first.HostStartedAt == 0 || first.Cwd != cwd || first.Tty != "ttys003" ||
		first.Home != e.ClaudeConfigDir || first.Status != StatusIdle || first.StartedAt == 0 || first.UpdatedAt != first.StartedAt {
		t.Errorf("record = %+v", first)
	}
	if first.Address() != first.Name+" ["+first.Ref+"]" {
		t.Errorf("Address() = %q", first.Address())
	}

	setClock(t, first.UpdatedAt+5000)
	second, err := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, Status: StatusBusy, PreferredName: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Name != first.Name || second.StartedAt != first.StartedAt || second.Status != StatusBusy ||
		second.UpdatedAt != first.UpdatedAt+5000 || second.Cwd != cwd || second.Tty != "ttys003" || second.HostPID != pid {
		t.Errorf("update changed the wrong fields: %+v", second)
	}
	if read, ok := Read(idA); !ok || read != second {
		t.Errorf("Read = %+v, %v", read, ok)
	}
	for _, bad := range []string{"../../evil", "", ".."} {
		if _, err := Upsert(Registration{ID: bad, Provider: proc.ProviderClaude}); err == nil {
			t.Errorf("Upsert(%q) should fail", bad)
		}
	}
}

func TestDefaultNames(t *testing.T) {
	e := testenv.New(t)
	cwd := filepath.Join(e.Root, "My Project")
	a, _ := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: cwd})
	b, _ := Upsert(Registration{ID: idB, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: cwd})
	if !generated.MatchString(a.Name) || !generated.MatchString(b.Name) || a.Name == b.Name {
		t.Errorf("names %q and %q", a.Name, b.Name)
	}
	long, _ := Upsert(Registration{ID: idC, Provider: proc.ProviderCodex, Account: "Work Acct",
		Cwd: filepath.Join(e.Root, "a-really-long-project-directory-name-for-names")})
	if !strings.HasPrefix(long.Name, "work-acct.a-really-long") || len(long.Name) > 40 {
		t.Errorf("long name %q (%d characters)", long.Name, len(long.Name))
	}
	if got := defaultName("工作号", "agy", "/x/My Project", idA, nil); !strings.HasPrefix(got, "agy.my-project.") {
		t.Errorf("an account without a slug falls back to the provider: %q", got)
	}
	if got := defaultName("", "", "", idA, nil); !strings.HasPrefix(got, "agent.session.") {
		t.Errorf("fallbacks: %q", got)
	}
}

// The four themes hold 80 distinct words in a fixed order, each short enough to leave room for the
// project part of a generated name.
func TestThemeWords(t *testing.T) {
	seen := map[string]bool{}
	word := regexp.MustCompile(`^[a-z]{1,7}$`)
	for _, theme := range themes {
		for _, w := range theme {
			if !word.MatchString(w) || seen[w] {
				t.Errorf("word %q is invalid or repeated", w)
			}
			seen[w] = true
		}
	}
	if len(seen) != 80 {
		t.Errorf("%d distinct words, want 80", len(seen))
	}
	first := [4]string{"echo", "nova", "breeze", "ruby"}
	last := [4]string{"dial", "meteor", "blaze", "glass"}
	for index, theme := range themes {
		if theme[0] != first[index] || theme[19] != last[index] {
			t.Errorf("theme %d runs %q … %q", index, theme[0], theme[19])
		}
	}
	if themes[3][3] != "diamond" || themes[3][15] != "opalite" {
		t.Errorf("materials 4 and 16 = %q, %q", themes[3][3], themes[3][15])
	}
}

// fakeRepo lays out a repository with a linked worktree the way git does, without running git: the
// main checkout's .git directory, and a worktree whose .git file points at .git/worktrees/<name>,
// whose commondir file points back at the shared .git.
func fakeRepo(t *testing.T, root string) (main, worktree, common string) {
	t.Helper()
	main = filepath.Join(root, "project")
	common = filepath.Join(main, ".git")
	worktree = filepath.Join(root, "project-wt", "feature")
	gitDir := filepath.Join(common, "worktrees", "feature")
	for _, dir := range []string{filepath.Join(main, "src"), gitDir, worktree} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(worktree, ".git"), "gitdir: "+gitDir+"\n")
	write(filepath.Join(gitDir, "commondir"), "../..\n")
	resolved, err := filepath.EvalSymlinks(common)
	if err != nil {
		t.Fatal(err)
	}
	return main, worktree, resolved
}

func themeOf(t *testing.T, name string) int {
	t.Helper()
	w := name[strings.LastIndex(name, ".")+1:]
	w = strings.TrimRight(w, "0123456789")
	for index, theme := range themes {
		for _, candidate := range theme {
			if candidate == w {
				return index
			}
		}
	}
	t.Fatalf("%q ends in no theme word", name)
	return -1
}

// Every checkout of one repository shares its theme; a directory outside Git uses itself.
func TestThemeByRepository(t *testing.T) {
	e := testenv.New(t)
	main, worktree, common := fakeRepo(t, e.Root)
	for _, dir := range []string{main, filepath.Join(main, "src"), worktree} {
		if got := themeKey(dir); got != common {
			t.Errorf("themeKey(%s) = %q, want the common dir %q", dir, got, common)
		}
	}
	plain := filepath.Join(e.Root, "plain")
	os.MkdirAll(plain, 0o755)
	if want, _ := filepath.EvalSymlinks(plain); themeKey(plain) != want {
		t.Errorf("outside Git themeKey = %q, want the directory %q", themeKey(plain), want)
	}

	// Sessions in the checkout, a subdirectory and the worktree all get words of the same theme,
	// chosen by their session IDs; the project segment still names the directory.
	want := hashIndex(common, len(themes))
	for index, dir := range []string{main, filepath.Join(main, "src"), worktree, main, worktree} {
		id := fmt.Sprintf("33333333-aaaa-4bbb-8ccc-%012d", index)
		s, err := Upsert(Registration{ID: id, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: dir})
		if err != nil {
			t.Fatal(err)
		}
		if got := themeOf(t, s.Name); got != want {
			t.Errorf("%s in %s has theme %d, want %d", s.Name, dir, got, want)
		}
		if prefix := "claude." + slug(filepath.Base(dir), 40) + "."; !strings.HasPrefix(s.Name, prefix) {
			t.Errorf("%s should start with %s", s.Name, prefix)
		}
		// The first three have distinct project segments, so nothing collides: the word is the one
		// the session ID picks.
		if w := themes[want][hashIndex(id, 20)]; index < 3 && !strings.HasSuffix(s.Name, "."+w) {
			t.Errorf("%s should end with the word %s its session ID picks", s.Name, w)
		}
	}
}

// Names taken by other online sessions move on within the theme, then number the first word.
func TestAllWordsTaken(t *testing.T) {
	e := testenv.New(t)
	setClock(t, time.Now().UnixMilli())
	cwd := filepath.Join(e.Root, "My Project")
	words := themes[hashIndex(themeKey(cwd), len(themes))]
	start := hashIndex(idA, len(words))
	for index, w := range words {
		if index == (start+7)%len(words) {
			continue // the one word left free
		}
		writeSession(t, Session{Session: fmt.Sprintf("filler-%03d", index), Ref: "000000", Provider: proc.ProviderClaude,
			Name: "claude.my-project." + w, NameSource: NameGenerated, UpdatedAt: now()})
	}
	got, err := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, Cwd: cwd})
	if want := "claude.my-project." + words[(start+7)%len(words)]; err != nil || got.Name != want {
		t.Errorf("name with one word free = %q, %v; want %q", got.Name, err, want)
	}
	writeSession(t, Session{Session: "filler-last", Ref: "000000", Provider: proc.ProviderClaude,
		Name: "claude.my-project." + words[(start+7)%len(words)], NameSource: NameGenerated, UpdatedAt: now()})
	got, err = Upsert(Registration{ID: idB, Provider: proc.ProviderClaude, Cwd: cwd})
	if want := "claude.my-project." + words[hashIndex(idB, len(words))] + "2"; err != nil || got.Name != want {
		t.Errorf("name with every word taken = %q, %v; want %q", got.Name, err, want)
	}
}

// Names already registered — old animal names and custom names — are kept.
func TestExistingNamesKept(t *testing.T) {
	e := testenv.New(t)
	main, _, _ := fakeRepo(t, e.Root)
	writeSession(t, Session{Session: idA, Ref: SessionRef(idA), Provider: proc.ProviderClaude, Cwd: main,
		Name: "claude.project.otter", NameSource: NameGenerated, StartedAt: 1, UpdatedAt: 1})
	writeSession(t, Session{Session: idB, Ref: SessionRef(idB), Provider: proc.ProviderCodex, Cwd: main,
		Name: "my-helper", NameSource: NameCustom, StartedAt: 1, UpdatedAt: 1})
	for id, want := range map[string]string{idA: "claude.project.otter", idB: "my-helper"} {
		s, err := Upsert(Registration{ID: id, Cwd: main, PreferredName: "other"})
		if err != nil || s.Name != want {
			t.Errorf("re-registering %s = %q, %v; want %q kept", id, s.Name, err, want)
		}
	}
}

func TestPreferredNames(t *testing.T) {
	e := testenv.New(t)
	cwd := filepath.Join(e.Root, "My Project")
	register := func(id, preferred string) Session {
		t.Helper()
		s, err := Upsert(Registration{ID: id, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: cwd, PreferredName: preferred})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := register(idA, " Frontend "); s.Name != "frontend" || s.NameSource != NameCustom {
		t.Errorf("preferred name = %q (%s)", s.Name, s.NameSource)
	}
	if s := register(idB, "frontend"); s.Name != "frontend-2" {
		t.Errorf("taken preferred name = %q, want frontend-2", s.Name)
	}
	if s := register(idC, "bad name [x]"); !generated.MatchString(s.Name) || s.NameSource != NameGenerated {
		t.Errorf("invalid preferred name = %q", s.Name)
	}
	long := strings.Repeat("a", 40)
	if got := customOrNumbered(long, "x", []Session{{Session: "y", Name: long}}); got != strings.Repeat("a", 38)+"-2" {
		t.Errorf("numbered long name = %q", got)
	}
	for in, ok := range map[string]bool{"frontend": true, "a": true, "-x": false, "has space": false, strings.Repeat("a", 41): false, "x[1]": false, "Été": false} {
		if _, got := NormalizeName(in); got != ok {
			t.Errorf("NormalizeName(%q) ok = %v, want %v", in, got, ok)
		}
	}
}

func TestRename(t *testing.T) {
	e := testenv.New(t)
	cwd := filepath.Join(e.Root, "repo")
	a, _ := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: cwd, PreferredName: "frontend"})
	b, _ := Upsert(Registration{ID: idB, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: cwd})

	previous, err := Rename(b.Session, "api-server")
	if err != nil || previous != b.Name {
		t.Fatalf("Rename = %q, %v", previous, err)
	}
	if s, _ := Read(b.Session); s.Name != "api-server" || s.NameSource != NameCustom {
		t.Errorf("after rename: %+v", s)
	}
	if _, err := Rename(b.Session, "frontend"); err == nil || err.Error() != fmt.Sprintf("The name frontend is taken by frontend [%s]; pick another.", a.Ref) {
		t.Errorf("rename to a taken name = %v", err)
	}
	if _, err := Rename(b.Session, "has space"); err == nil || !strings.HasPrefix(err.Error(), "Names may only contain") {
		t.Errorf("invalid rename = %v", err)
	}
	if _, err := Rename(idC, "x"); err == nil || err.Error() != "This session isn't registered yet." {
		t.Errorf("rename of an unregistered session = %v", err)
	}
	// An offline session does not hold its name.
	writeSession(t, Session{Session: idC, Ref: SessionRef(idC), Provider: proc.ProviderClaude, Name: "ghost", UpdatedAt: now() - 7*3600*1000})
	if _, err := Rename(b.Session, "ghost"); err != nil {
		t.Errorf("the name of an offline session should be free: %v", err)
	}
}

// Concurrent registrations with one preferred name get distinct names.
func TestConcurrentRegistration(t *testing.T) {
	e := testenv.New(t)
	setClock(t, time.Now().UnixMilli())
	var wg sync.WaitGroup
	names := make([]string, 8)
	for index := range names {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			s, err := Upsert(Registration{ID: fmt.Sprintf("race-%d", index), Provider: proc.ProviderClaude,
				Cwd: e.Root, PreferredName: "shared"})
			if err != nil {
				t.Error(err)
			}
			names[index] = s.Name
		}(index)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Errorf("duplicate name %q among %q", name, names)
		}
		seen[name] = true
	}
}

func TestLivenessAndOnline(t *testing.T) {
	e := testenv.New(t)
	claudePID := startHost(t, e, proc.ProviderClaude)
	started, _ := proc.StartTime(claudePID)
	stamp := time.Now().UnixMilli()

	reused := exec.Command(testenv.Sleeper(t), "30") // a live PID that is not a provider
	if err := reused.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { reused.Process.Kill(); reused.Wait() }()
	dead := exec.Command(testenv.Sleeper(t), "0")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	boot, err := proc.BootTime()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		s    Session
		live bool
	}{
		{"live host", Session{Provider: proc.ProviderClaude, HostPID: claudePID, HostStartedAt: started}, true},
		{"live host without start time", Session{Provider: proc.ProviderClaude, HostPID: claudePID}, true},
		{"start time 1.5 s off", Session{Provider: proc.ProviderClaude, HostPID: claudePID, HostStartedAt: started - 1500}, true},
		{"PID reused after reboot", Session{Provider: proc.ProviderClaude, HostPID: claudePID, HostStartedAt: started - 10000}, false},
		{"wrong provider", Session{Provider: proc.ProviderCodex, HostPID: claudePID}, false},
		{"PID reused by another program", Session{Provider: proc.ProviderClaude, HostPID: reused.Process.Pid}, false},
		{"dead PID", Session{Provider: proc.ProviderClaude, HostPID: dead.Process.Pid}, false},
		{"no PID, recent", Session{Provider: proc.ProviderClaude, UpdatedAt: stamp - 60000}, true},
		{"no PID, 6 h old", Session{Provider: proc.ProviderClaude, UpdatedAt: stamp - 6*3600*1000}, false},
		{"no PID, before boot", Session{Provider: proc.ProviderClaude, UpdatedAt: boot - 1}, false},
	}
	for _, c := range cases {
		if got := Live(c.s); got != c.live {
			t.Errorf("%s: Live = %v, want %v", c.name, got, c.live)
		}
	}

	writeSession(t, Session{Session: idB, Ref: SessionRef(idB), Provider: proc.ProviderClaude, HostPID: claudePID, HostStartedAt: started, Name: "b", StartedAt: 2})
	writeSession(t, Session{Session: idA, Ref: SessionRef(idA), Provider: proc.ProviderClaude, UpdatedAt: stamp, Name: "a", StartedAt: 1})
	writeSession(t, Session{Session: idC, Ref: SessionRef(idC), Provider: proc.ProviderClaude, HostPID: claudePID, HostStartedAt: started - 10000, Name: "c", StartedAt: 0})
	online, err := Online()
	if err != nil {
		t.Fatal(err)
	}
	if len(online) != 2 || online[0].Session != idA || online[1].Session != idB {
		t.Fatalf("Online = %+v", online)
	}
	if _, ok := Read(idC); ok {
		t.Error("the offline record should have been removed")
	}
	if err := RemoveSession(idA); err != nil {
		t.Fatal(err)
	}
	if _, ok := Read(idA); ok {
		t.Error("RemoveSession left the record")
	}
	if err := RemoveSession(idA); err != nil {
		t.Errorf("removing a missing record = %v", err)
	}
	// A stray file whose name does not match its session field is ignored.
	dir, _ := subdir("sessions")
	os.WriteFile(filepath.Join(dir, "stray.json"), []byte(`{"session":"other","provider":"claude"}`), 0o600)
	if online, _ := Online(); len(online) != 1 {
		t.Errorf("Online with a stray file = %+v", online)
	}
}

// Notice names are short, allocated once and kept: the last part of a generated name, a theme word
// for a custom name, -2, -3 … within one provider; an earlier record gets one on its next
// registration and reads as its fallback until then.
func TestNoticeNames(t *testing.T) {
	e := testenv.New(t)
	codex := func() int { return startHost(t, e, proc.ProviderCodex) }

	generated, _ := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: e.Root})
	if generated.NoticeName == "" || generated.NoticeName != lastPart(generated.Name) {
		t.Errorf("generated %q has notice name %q", generated.Name, generated.NoticeName)
	}
	custom, _ := Upsert(Registration{ID: idB, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: e.Root,
		PreferredName: "a-rather-long-custom-session-name"})
	word := themes[hashIndex(themeKey(e.Root), len(themes))][hashIndex(idB, len(themes[0]))]
	if custom.NameSource != NameCustom || (custom.NoticeName != word && custom.NoticeName != word+"-2") {
		t.Errorf("custom %q has notice name %q, want %q", custom.Name, custom.NoticeName, word)
	}

	// Two codex sessions show "radar" and "radar-2"; a claude "radar" doesn't count for codex.
	for id, notice := range map[string]string{"c1": "radar", "c2": "radar-2"} {
		writeSession(t, Session{Session: id, Ref: SessionRef(id), Provider: proc.ProviderCodex, HostPID: codex(), Name: "codex.x." + id, NameSource: NameGenerated, NoticeName: notice})
	}
	writeSession(t, Session{Session: "c3", Ref: SessionRef("c3"), Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Name: "claude.x.c3", NameSource: NameGenerated, NoticeName: "radar-3"})
	// An earlier codex record without a notice name reads as its fallback, then gets one.
	old := Session{Session: "c4", Ref: SessionRef("c4"), Provider: proc.ProviderCodex, HostPID: codex(), Name: "codex.proj.radar", NameSource: NameGenerated}
	writeSession(t, old)
	if old.Notice() != "radar" {
		t.Errorf("fallback = %q", old.Notice())
	}
	upgraded, _ := Upsert(Registration{ID: "c4"})
	if upgraded.NoticeName != "radar-3" || upgraded.Name != "codex.proj.radar" {
		t.Errorf("earlier record = %+v", upgraded)
	}
	// Renaming and another session leaving keep it.
	if _, err := Rename("c4", "renamed"); err != nil {
		t.Fatal(err)
	}
	RemoveSession("c1")
	if again, _ := Upsert(Registration{ID: "c4", Status: StatusBusy}); again.NoticeName != "radar-3" || again.Name != "renamed" {
		t.Errorf("after rename and a leave = %+v", again)
	}

	// An earlier generated record renamed before it registered again keeps the old last part.
	writeSession(t, Session{Session: "c5", Ref: SessionRef("c5"), Provider: proc.ProviderCodex, HostPID: codex(), Name: "codex.cross-ping.cyclone", NameSource: NameGenerated})
	if _, err := Rename("c5", "a-rather-long-name-chosen-later"); err != nil {
		t.Fatal(err)
	}
	if s, _ := Read("c5"); s.NoticeName != "cyclone" || s.Name != "a-rather-long-name-chosen-later" {
		t.Errorf("renamed earlier record = %+v", s)
	}
	// An earlier online custom record gets its notice name from the online listing, with the same
	// suffix rule; never its ref.
	themeWord := func(id string) string {
		return themes[hashIndex(themeKey(""), len(themes))][hashIndex(id, len(themes[0]))]
	}
	writeSession(t, Session{Session: "c6", Ref: SessionRef("c6"), Provider: proc.ProviderCodex, HostPID: codex(), Name: "codex.p." + themeWord("c7"), NameSource: NameGenerated, NoticeName: themeWord("c7")})
	writeSession(t, Session{Session: "c7", Ref: SessionRef("c7"), Provider: proc.ProviderCodex, HostPID: codex(), Name: "a-long-custom-name", NameSource: NameCustom})
	online, _ := Online()
	for _, s := range online {
		if s.Session == "c7" && s.NoticeName != themeWord("c7")+"-2" {
			t.Errorf("listed earlier custom record = %+v", s)
		}
	}
	if s, _ := Read("c7"); s.NoticeName != themeWord("c7")+"-2" {
		t.Errorf("stored earlier custom record = %+v", s)
	}

	for _, c := range []struct{ id, name, source, want string }{
		{"x1", "codex.cross-ping.cyclone", NameGenerated, "cyclone"},
		{"x1", "a-rather-long-custom-session-name", NameCustom, themeWord("x1")},
		{"x2", "codex.p.Bad_Word", NameGenerated, themeWord("x2")},
		{"x3", "", "", themeWord("x3")},
	} {
		if got := NoticeFallback(c.id, c.name, c.source, ""); got != c.want {
			t.Errorf("NoticeFallback(%q, %q, %q) = %q, want %q", c.id, c.name, c.source, got, c.want)
		}
	}
}

// A host matched only through CROSS_PING_AGY_BIN stays online, and keeps its messages, for a caller
// without that variable; an old record, a changed start time and another program are still judged
// by the caller's own matching.
func TestVerifiedHostName(t *testing.T) {
	testenv.New(t)
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// This test process is the host: its executable is not named agy.
	pid := os.Getpid()
	argv, ok := proc.Arguments(pid)
	started, startKnown := proc.StartTime(pid)
	if !ok || !startKnown || proc.HostName(argv) != proc.HostName([]string{exe}) {
		t.Fatalf("own arguments %q, start time %v", argv, startKnown)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	s, err := Upsert(Registration{ID: idC, Provider: proc.ProviderAgy, HostPID: pid})
	if err != nil || s.HostName != proc.HostName(argv) || s.HostStartedAt != started {
		t.Fatalf("Upsert = %+v, %v", s, err)
	}
	m := queueMessage(t, []string{inboxDir, idC}, local(s), now(), Pending)

	t.Setenv("CROSS_PING_AGY_BIN", "") // e.g. a Claude hook sweeping, or a Codex session sending
	if proc.MatchesProvider(proc.ProviderAgy, argv) {
		t.Fatal("the host should not match without the variable")
	}
	if !Live(s) {
		t.Error("the verified host is offline without the variable")
	}
	if online, err := Online(); err != nil || len(online) != 1 || online[0].Session != idC {
		t.Errorf("Online = %+v, %v", online, err)
	}
	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, m.ID); r.Status != Pending || !exists(t, inboxDir, idC, m.ID+".json") {
		t.Errorf("the sweep abandoned the message: %+v", r)
	}
	if _, ok := Read(idC); !ok {
		t.Error("the record was removed")
	}

	// An old record without hostName is judged as before, until the next registration verifies it.
	old := Session{Session: idB, Ref: SessionRef(idB), Provider: proc.ProviderAgy, HostPID: pid, HostStartedAt: started, Name: "b"}
	writeSession(t, old)
	if Live(old) {
		t.Error("an old record matched without the variable")
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	if s, _ := Upsert(Registration{ID: idB, HostPID: pid}); s.HostName != proc.HostName(argv) {
		t.Errorf("re-registration = %+v", s)
	}
	t.Setenv("CROSS_PING_AGY_BIN", "")
	if s, _ := Read(idB); !Live(s) {
		t.Errorf("the re-registered record is offline: %+v", s)
	}

	other := exec.Command(testenv.Sleeper(t), "30") // a live PID of another program
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	if s, _ := Upsert(Registration{ID: idA, Provider: proc.ProviderAgy, HostPID: other.Process.Pid}); s.HostName != "" {
		t.Errorf("an unverified host stored its name: %+v", s)
	}
	t.Setenv("CROSS_PING_AGY_BIN", "")
	otherStarted, ok := proc.StartTime(other.Process.Pid)
	if !ok {
		t.Fatal("no start time for the other program")
	}
	verified := Session{Provider: proc.ProviderAgy, HostPID: pid, HostStartedAt: started, HostName: s.HostName}
	cases := []struct {
		name string
		s    Session
	}{
		{"start time 10 s off", Session{Provider: proc.ProviderAgy, HostPID: pid, HostStartedAt: started - 10000, HostName: s.HostName}},
		{"no start time", Session{Provider: proc.ProviderAgy, HostPID: pid, HostName: s.HostName}},
		{"another name", Session{Provider: proc.ProviderAgy, HostPID: pid, HostStartedAt: started, HostName: "agy-other"}},
		{"PID of another program", Session{Provider: proc.ProviderAgy, HostPID: other.Process.Pid, HostStartedAt: otherStarted, HostName: s.HostName}},
	}
	for _, c := range cases {
		if Live(c.s) {
			t.Errorf("%s: online", c.name)
		}
	}
	if !Live(verified) {
		t.Error("verified: offline")
	}
}

// An agy session hosted by the desktop app's agent host is registered under the app's host name and
// stays online while that PID is still the app's agent host; conversations sharing the host are
// each online.
func TestAppHostSession(t *testing.T) {
	testenv.New(t)
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid() // stands in for the app's agent host
	isApp := true
	saved := appHost
	appHost = func(p int) bool { return isApp && p == pid }
	t.Cleanup(func() { appHost = saved })
	started, _ := proc.StartTime(pid)

	a, err := Upsert(Registration{ID: idA, Provider: proc.ProviderAgy, HostPID: pid})
	if err != nil || a.HostName != proc.AppHostName || a.HostStartedAt != started {
		t.Fatalf("Upsert = %+v, %v", a, err)
	}
	b, _ := Upsert(Registration{ID: idB, Provider: proc.ProviderAgy, HostPID: pid})
	if online, err := Online(); err != nil || len(online) != 2 {
		t.Errorf("Online = %+v, %v; want both conversations", online, err)
	}
	if c, _ := Upsert(Registration{ID: idC, Provider: proc.ProviderClaude, HostPID: pid}); c.HostName == proc.AppHostName {
		t.Errorf("a claude session took the app's host name: %+v", c)
	}
	if Live(Session{Provider: proc.ProviderClaude, HostPID: pid, HostStartedAt: started, HostName: proc.AppHostName}) {
		t.Error("the app's host name made a claude record online")
	}
	if Live(Session{Provider: proc.ProviderAgy, HostPID: pid, HostStartedAt: started - 10000, HostName: proc.AppHostName}) {
		t.Error("a reused PID stayed online")
	}

	// The PID no longer runs the app's agent host, even if its arguments now match agy.
	isApp = false
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	if Live(a) || Live(b) {
		t.Error("an app session stayed online after its PID stopped being the app's agent host")
	}
	if s, _ := Upsert(Registration{ID: idA, HostPID: pid}); s.HostName == proc.AppHostName {
		t.Errorf("re-registration kept the app's host name: %+v", s)
	}
}

// An earlier remote party's fallback takes only the word of a generated-form name.
func TestRemoteNoticeFallback(t *testing.T) {
	byIdentity := RemoteNoticeFallback("peer/remote", "")
	for name, want := range map[string]string{
		"codex.cross-ping.cyclone": "cyclone",
		"claude.app.radar2":        "radar2",
		"my.project.thing":         byIdentity, // three parts, but not a theme word
		"x.cyclone":                byIdentity, // not the generated form
		"a.b.c.cyclone":            byIdentity,
		"xp-core":                  byIdentity,
		".app.cyclone":             byIdentity,
	} {
		if got := RemoteNoticeFallback("peer/remote", name); got != want {
			t.Errorf("RemoteNoticeFallback(%q) = %q, want %q", name, got, want)
		}
	}
	if RemoteNoticeFallback("peer/other", "xp-core") == "" {
		t.Error("an identity always selects a word")
	}
}
