package core

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// setNow fixes core's clock at t0 and returns a function that moves it.
func setNow(t *testing.T, t0 int64) func(int64) {
	t.Helper()
	previous := now
	current := t0
	now = func() int64 { return current }
	t.Cleanup(func() { now = previous })
	return func(ms int64) { current += ms }
}

// reserveSetup gives A and B (live hosts) a working directory in a plain directory, which is its
// own root.
func reserveSetup(t *testing.T) (e *testenv.Env, a, b store.Session, repo, root string) {
	t.Helper()
	e, a, b = enabled(t)
	repo = filepath.Join(e.Root, "repo")
	for _, dir := range []string{"src/api", "src/web", "docs"} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root, err := RepoRoot(repo)
	if err != nil {
		t.Fatal(err)
	}
	a.Cwd, b.Cwd = repo, repo
	return e, a, b, repo, root
}

func mustReserve(t *testing.T, s store.Session, paths, reason, ttl any) ReserveResult {
	t.Helper()
	r, err := Reserve(s, paths, reason, ttl)
	if err != nil {
		t.Fatalf("Reserve(%v) = %v", paths, err)
	}
	return r
}

func patternsOf(rs []Reservation, session string) []string {
	var list []string
	for _, r := range rs {
		if session == "" || r.Session == session {
			list = append(list, r.Pattern)
		}
	}
	slices.Sort(list)
	return list
}

func active(t *testing.T, root string) []Reservation {
	t.Helper()
	rs, err := Active(root)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// Request checks fail without storing anything.
func TestReserveRequest(t *testing.T) {
	_, a, _, _, root := reserveSetup(t)
	t0 := int64(1_800_000_000_000)
	setNow(t, t0)

	fifty := make([]any, 51)
	for index := range fifty {
		fifty[index] = fmt.Sprint("f", index)
	}
	failures := []struct {
		paths, ttl any
		want       string
	}{
		{[]any{}, nil, "Reserve between 1 and 50 paths at a time."},
		{fifty, nil, "Reserve between 1 and 50 paths at a time."},
		{strings.Repeat("a", 301), nil, "Path " + strings.Repeat("a", 301) + " is invalid or not inside the current repository " + root + "."},
		{nil, nil, "Path undefined is invalid or not inside the current repository " + root + "."},
		{[]any{"src", "/etc/passwd"}, nil, "Path /etc/passwd is invalid or not inside the current repository " + root + "."},
		{"../outside.ts", nil, "Path ../outside.ts is invalid or not inside the current repository " + root + "."},
	}
	for _, ttl := range []any{"", "abc", 0.0, 481.0, math.Inf(1), "Infinity", "0x10", true, []any{5.0}} {
		failures = append(failures, struct {
			paths, ttl any
			want       string
		}{"src", ttl, "ttl_minutes must be between 1 and 480."})
	}
	for _, f := range failures {
		if _, err := Reserve(a, f.paths, "", f.ttl); err == nil || err.Error() != f.want {
			t.Errorf("Reserve(%.40v, ttl %v) = %v; want %q", f.paths, f.ttl, err, f.want)
		}
	}
	noCwd := a
	noCwd.Cwd = ""
	if _, err := Reserve(noCwd, "src", "", nil); err == nil || err.Error() != "Can't determine the repository directory of the current session." {
		t.Errorf("no cwd: %v", err)
	}
	if store.HasReservations() {
		t.Fatal("a failed request stored a reservation")
	}

	for _, c := range []struct {
		ttl  any
		want float64
	}{{nil, 30}, {"15", 15}, {" 2.5 ", 2.5}, {480.0, 480}, {json.Number("1"), 1}} {
		r := mustReserve(t, a, "src", "", c.ttl)
		if r.TTLMinutes != c.want || r.Root != root {
			t.Errorf("ttl %v = %v in %q", c.ttl, r.TTLMinutes, r.Root)
		}
		if got, _ := store.ReadReservation(store.ReservationID(a.Session, root, "src")); got.ExpiresAt != t0+int64(c.want*60000) {
			t.Errorf("ttl %v: expiresAt = %d", c.ttl, got.ExpiresAt-t0)
		}
	}

	// A single string is one path; duplicates collapse; the reason is cut to 200 characters.
	r := mustReserve(t, a, []any{"src/a.go", "./src/a.go", root + "/src/a.go"}, "  "+strings.Repeat("é", 300)+"  ", nil)
	if !slices.Equal(r.Patterns, []string{"src/a.go"}) {
		t.Errorf("patterns = %q", r.Patterns)
	}
	stored, _ := store.ReadReservation(store.ReservationID(a.Session, root, "src/a.go"))
	if utf8.RuneCountInString(stored.Reason) != 200 || stored.Reason != strings.Repeat("é", 200) {
		t.Errorf("reason has %d characters", utf8.RuneCountInString(stored.Reason))
	}
}

// Overlaps are reported with the holder and stored anyway; renewal keeps createdAt and
// acknowledgedBy.
func TestReserveConflictsAndRenewal(t *testing.T) {
	_, a, b, repo, root := reserveSetup(t)
	t0 := int64(1_800_000_000_000)
	advance := setNow(t, t0)

	if r := mustReserve(t, a, "src", "refactor api", nil); len(r.Conflicts) != 0 {
		t.Fatalf("first reservation conflicts: %+v", r.Conflicts)
	}
	r := mustReserve(t, b, []any{"src/**/*.ts", "docs"}, "", nil)
	if len(r.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v", r.Conflicts)
	}
	c := r.Conflicts[0]
	if c.Pattern != "src/**/*.ts" || c.Other.Pattern != "src" || c.Holder.Session != a.Session || c.Other.Reason != "refactor api" {
		t.Errorf("conflict = %+v", c)
	}
	if text := Describe(c.Other, c.Holder, t0); text != "src  ·  "+a.Address()+"  ·  30 min left  ·  refactor api" {
		t.Errorf("Describe = %q", text)
	}
	if got := patternsOf(active(t, root), ""); !slices.Equal(got, []string{"docs", "src", "src/**/*.ts"}) {
		t.Errorf("active = %q; a conflicting request is stored too", got)
	}

	// B is paused once by A's reservation; A then renews it.
	if hits, err := GuardHits(b.Session, repo, []string{"src/x.ts"}); err != nil || len(hits) != 1 {
		t.Fatalf("guard = %+v, %v", hits, err)
	}
	advance(60_000)
	mustReserve(t, a, "src", "new reason", 60.0)
	mine := []Reservation{}
	for _, r := range active(t, root) {
		if r.Session == a.Session {
			mine = append(mine, r)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("A holds %d records after renewal", len(mine))
	}
	if got := mine[0]; got.CreatedAt != t0 || got.ExpiresAt != t0+60_000+3_600_000 || got.Reason != "new reason" ||
		!slices.Equal(got.AcknowledgedBy, []string{b.Session}) {
		t.Errorf("renewed = %+v", got)
	}
	if hits, _ := GuardHits(b.Session, repo, []string{"src/y.ts"}); len(hits) != 0 {
		t.Error("renewal paused B again")
	}
}

// Of two concurrent requests for the same new path, exactly one — the later — reports the conflict,
// every round.
func TestReserveConcurrent(t *testing.T) {
	_, a, b, _, _ := reserveSetup(t)
	for round := 0; round < 10; round++ {
		path := fmt.Sprintf("new/file%d.go", round)
		results := make([]ReserveResult, 2)
		var wg sync.WaitGroup
		for index, s := range []store.Session{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[index] = mustReserve(t, s, path, "", nil)
			}()
		}
		wg.Wait()
		if n := len(results[0].Conflicts) + len(results[1].Conflicts); n != 1 {
			t.Errorf("round %d: %d conflicts reported, want 1", round, n)
		}
	}
}

// Expired and offline reservations stop being active and are deleted on reading; reading never
// removes active ones.
func TestReservationLifetime(t *testing.T) {
	_, a, b, _, root := reserveSetup(t)
	advance := setNow(t, 1_800_000_000_000)
	mustReserve(t, a, "src", "", 1.0)
	mustReserve(t, b, "docs", "", nil)
	if got := patternsOf(active(t, root), ""); !slices.Equal(got, []string{"docs", "src"}) {
		t.Fatalf("active = %q", got)
	}
	advance(61_000)
	mustReserve(t, a, "src/web", "", nil)
	if got := patternsOf(active(t, root), ""); !slices.Equal(got, []string{"docs", "src/web"}) {
		t.Errorf("after expiry = %q", got)
	}
	if _, ok := store.ReadReservation(store.ReservationID(a.Session, root, "src")); ok {
		t.Error("the expired reservation was not deleted")
	}
	if got := patternsOf(active(t, ""), a.Session); !slices.Equal(got, []string{"src/web"}) {
		t.Errorf("listing all roots removed A's active reservation: %q", got)
	}

	host, _ := os.FindProcess(b.HostPID)
	host.Kill()
	host.Wait()
	if got := patternsOf(active(t, root), ""); !slices.Equal(got, []string{"src/web"}) {
		t.Errorf("after B went offline = %q", got)
	}
	if _, ok := store.ReadReservation(store.ReservationID(b.Session, root, "docs")); ok {
		t.Error("the offline holder's reservation was not deleted")
	}
}

// Release checks its argument before changing anything.
func TestRelease(t *testing.T) {
	e, a, _, _, root := reserveSetup(t)
	mustReserve(t, a, []any{"src/api", "src/web", "docs"}, "", nil)
	other := filepath.Join(e.Root, "other")
	os.MkdirAll(other, 0o755)
	elsewhere := a
	elsewhere.Cwd = other
	mustReserve(t, elsewhere, "x", "", nil)

	for _, bad := range []any{"src/api", json.RawMessage("null"), 42.0, []any{42.0}, []any{"docs", nil}} {
		if _, released, err := Release(a, bad); err == nil || err.Error() != "paths must be an array of strings." || released != nil {
			t.Errorf("Release(%v) = %q, %v", bad, released, err)
		}
	}
	if got := patternsOf(active(t, ""), ""); len(got) != 4 {
		t.Fatalf("a failed release changed reservations: %q", got)
	}
	if gotRoot, released, err := Release(a, []any{}); err != nil || len(released) != 0 || gotRoot != root {
		t.Errorf("Release([]) = %q, %q, %v", gotRoot, released, err)
	}
	if _, released, err := Release(a, []any{"./src/api", "../outside", "missing"}); err != nil || !slices.Equal(released, []string{"src/api"}) {
		t.Errorf("Release(src/api) = %q, %v", released, err)
	}
	_, released, err := Release(a, nil)
	slices.Sort(released)
	if err != nil || !slices.Equal(released, []string{"docs", "src/web"}) {
		t.Errorf("Release(all) = %q, %v", released, err)
	}
	if got := patternsOf(active(t, ""), ""); !slices.Equal(got, []string{"x"}) {
		t.Errorf("the other root lost its reservation: %q", got)
	}
}

// ReleaseAll and session end release every root.
func TestReleaseAllAndEndSession(t *testing.T) {
	e, a, b, _, _ := reserveSetup(t)
	other := filepath.Join(e.Root, "other")
	os.MkdirAll(other, 0o755)
	elsewhere := a
	elsewhere.Cwd = other
	reserveBoth := func() {
		mustReserve(t, a, "src", "", nil)
		mustReserve(t, elsewhere, "y", "", nil)
		mustReserve(t, b, "docs", "", nil)
	}
	reserveBoth()
	if err := ReleaseAll(a.Session); err != nil {
		t.Fatal(err)
	}
	if got := patternsOf(active(t, ""), ""); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("after ReleaseAll = %q", got)
	}
	reserveBoth()
	if err := store.EndSession(a.Session); err != nil {
		t.Fatal(err)
	}
	if got := patternsOf(store.ListReservations(), ""); !slices.Equal(got, []string{"docs"}) {
		t.Errorf("after session end = %q", got)
	}
}

// Each editor is paused once per reservation; the holder, unreserved files and retries pass; a file
// reserved through a link is hit from its physical path.
func TestGuardHits(t *testing.T) {
	e, a, b, repo, _ := reserveSetup(t)
	c := session(t, e, idC, proc.ProviderClaude, "gamma")
	link := filepath.Join(e.Root, "link")
	if err := os.Symlink(filepath.Join(repo, "src"), link); err != nil {
		t.Fatal(err)
	}
	mustReserve(t, a, "src/api", "api work", nil)
	if r := mustReserve(t, a, filepath.Join(link, "new.ts"), "", nil); !slices.Equal(r.Patterns, []string{"src/new.ts"}) {
		t.Fatalf("linked path = %q", r.Patterns)
	}

	hits, err := GuardHits(b.Session, repo, []string{"src/api/x.ts"})
	if err != nil || len(hits) != 1 || hits[0].Pattern != "src/api/x.ts" || hits[0].Other.Pattern != "src/api" ||
		hits[0].Holder.Session != a.Session || hits[0].Other.Reason != "api work" {
		t.Fatalf("first edit = %+v, %v", hits, err)
	}
	for _, files := range [][]string{{"src/api/x.ts"}, {"src/api/y.ts"}, {"README.md"}} {
		if hits, err := GuardHits(b.Session, repo, files); err != nil || len(hits) != 0 {
			t.Errorf("B editing %q = %+v, %v; want allowed", files, hits, err)
		}
	}
	if hits, _ := GuardHits(a.Session, repo, []string{"src/api/x.ts"}); len(hits) != 0 {
		t.Error("the holder was paused by its own reservation")
	}
	if hits, _ := GuardHits(b.Session, repo, []string{filepath.Join(repo, "src", "new.ts")}); len(hits) != 1 || hits[0].Other.Pattern != "src/new.ts" {
		t.Errorf("physical path of a file reserved through a link = %+v", hits)
	}

	// C is a new editor: paused once for two files under one reservation; "[id].ts" is an ordinary
	// unreserved path.
	hits, _ = GuardHits(c.Session, repo, []string{"src/api/z.ts", "./src/api/w.ts", "src/[id].ts"})
	if len(hits) != 2 || hits[0].Pattern != "src/api/z.ts" || hits[1].Pattern != "src/api/w.ts" {
		t.Errorf("C = %+v", hits)
	}
	record, _ := store.ReadReservation(hits[0].Other.ID)
	if !slices.Equal(record.AcknowledgedBy, []string{b.Session, c.Session}) {
		t.Errorf("acknowledgedBy = %q", record.AcknowledgedBy)
	}
}

// Six editors acknowledging one reservation at once are all recorded, each paused exactly once.
func TestGuardConcurrentAcknowledgements(t *testing.T) {
	e, a, _, repo, root := reserveSetup(t)
	mustReserve(t, a, "src", "", nil)
	editors := make([]store.Session, 6)
	for index := range editors {
		editors[index] = session(t, e, fmt.Sprintf("55555555-aaaa-4bbb-8ccc-%012d", index), proc.ProviderCodex, fmt.Sprint("editor", index))
	}
	counts := make([]int, len(editors))
	var wg sync.WaitGroup
	for index, editor := range editors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 2 {
				hits, err := GuardHits(editor.Session, repo, []string{"src/a.go"})
				if err != nil {
					t.Error(err)
				}
				counts[index] += len(hits)
			}
		}()
	}
	wg.Wait()
	for index, count := range counts {
		if count != 1 {
			t.Errorf("editor %d was paused %d times", index, count)
		}
	}
	record, _ := store.ReadReservation(store.ReservationID(a.Session, root, "src"))
	if len(record.AcknowledgedBy) != 6 {
		t.Errorf("acknowledgedBy = %q", record.AcknowledgedBy)
	}
}

// Nothing is looked up or acknowledged while editGuard or cross-ping is off.
func TestGuardOff(t *testing.T) {
	_, a, b, repo, root := reserveSetup(t)
	mustReserve(t, a, "src", "", nil)
	options := store.DefaultOptions()
	options.EditGuard = false
	store.SetEnabled(true, options)
	if hits, err := GuardHits(b.Session, repo, []string{"src/a.go"}); err != nil || len(hits) != 0 {
		t.Errorf("editGuard off = %+v, %v", hits, err)
	}
	store.SetEnabled(false, store.Options{})
	if hits, err := GuardHits(b.Session, repo, []string{"src/a.go"}); err != nil || len(hits) != 0 {
		t.Errorf("cross-ping off = %+v, %v", hits, err)
	}
	if record, _ := store.ReadReservation(store.ReservationID(a.Session, root, "src")); len(record.AcknowledgedBy) != 0 {
		t.Errorf("acknowledged while off: %q", record.AcknowledgedBy)
	}
	store.SetEnabled(true, store.DefaultOptions())
	if hits, _ := GuardHits(b.Session, repo, []string{"src/a.go"}); len(hits) != 1 {
		t.Error("the guard should pause again once it is on")
	}
}

// Each worktree is its own root, independent of the Git common dir that names sessions.
func TestReservationsByWorktree(t *testing.T) {
	e, a, b, _, _ := reserveSetup(t)
	e.UseGit(t)
	main := filepath.Join(e.Root, "main")
	os.MkdirAll(filepath.Join(main, "src"), 0o755)
	git(t, main, "init", "-q")
	git(t, main, "-c", "user.email=t@example.invalid", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x")
	worktree := filepath.Join(e.Root, "wt")
	git(t, main, "worktree", "add", "-q", worktree)
	os.MkdirAll(filepath.Join(worktree, "src"), 0o755)

	a.Cwd, b.Cwd = main, worktree
	held := mustReserve(t, a, "src", "", nil)
	r := mustReserve(t, b, "src", "", nil)
	if r.Root == held.Root || len(r.Conflicts) != 0 {
		t.Errorf("worktree root %q vs %q, conflicts %+v", r.Root, held.Root, r.Conflicts)
	}
	if hits, _ := GuardHits(b.Session, filepath.Join(worktree, "src"), []string{"a.go"}); len(hits) != 0 {
		t.Errorf("a reservation in the main checkout paused an edit in the worktree: %+v", hits)
	}
	if hits, _ := GuardHits(b.Session, main, []string{"src/a.go"}); len(hits) != 1 {
		t.Errorf("an edit in the main checkout = %+v", hits)
	}
	if got := patternsOf(active(t, held.Root), ""); !slices.Equal(got, []string{"src"}) {
		t.Errorf("Active(main root) = %q", got)
	}
}

// A request that fails part-way changes nothing on disk — new reservations it had written are
// removed and a renewed one keeps its previous record — so the error the caller gets matches the
// stored state.
func TestReserveFailureChangesNothing(t *testing.T) {
	e, a, b, repo, root := reserveSetup(t)
	t0 := int64(1_800_000_000_000)
	advance := setNow(t, t0)
	mustReserve(t, a, "src", "original", 10.0)
	if hits, _ := GuardHits(b.Session, repo, []string{"src/x.go"}); len(hits) != 1 {
		t.Fatal("B should be paused once")
	}
	before, _ := store.ReadReservation(store.ReservationID(a.Session, root, "src"))

	// The record of "docs" cannot be written: its file name is taken by a directory.
	blocked := filepath.Join(e.StateDir, "reservations", store.ReservationID(a.Session, root, "docs")+".json")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	advance(60_000)
	r, err := Reserve(a, []any{"lib", "src", "docs", "tools"}, "batch", 60.0)
	if err == nil || !strings.HasPrefix(err.Error(), "Couldn't reserve docs: ") || strings.Contains(err.Error(), "Undoing") ||
		len(r.Patterns) != 0 || len(r.Conflicts) != 0 {
		t.Fatalf("Reserve = %+v, %v", r, err)
	}
	after, ok := store.ReadReservation(before.ID)
	if !ok || after.Reason != "original" || after.ExpiresAt != before.ExpiresAt || after.CreatedAt != t0 ||
		!slices.Equal(after.AcknowledgedBy, []string{b.Session}) {
		t.Errorf("the renewed reservation was not restored: %+v, want %+v", after, before)
	}
	if got := patternsOf(store.ListReservations(), ""); !slices.Equal(got, []string{"src"}) {
		t.Errorf("stored after the failure = %q, want only the original src", got)
	}
	if hits, _ := GuardHits(b.Session, repo, []string{"src/y.go"}); len(hits) != 0 {
		t.Error("the restored reservation paused B again")
	}

	// Once the obstacle is gone the same request succeeds: src renewed, the others new.
	os.Remove(blocked)
	r = mustReserve(t, a, []any{"lib", "src", "docs", "tools"}, "batch", 60.0)
	if !slices.Equal(r.Patterns, []string{"lib", "src", "docs", "tools"}) {
		t.Errorf("retry = %+v", r)
	}
	renewed, _ := store.ReadReservation(before.ID)
	if renewed.CreatedAt != t0 || renewed.Reason != "batch" || !slices.Equal(renewed.AcknowledgedBy, []string{b.Session}) {
		t.Errorf("renewed on retry = %+v", renewed)
	}
	if fresh, _ := store.ReadReservation(store.ReservationID(a.Session, root, "lib")); fresh.CreatedAt != t0+60_000 || len(fresh.AcknowledgedBy) != 0 {
		t.Errorf("new on retry = %+v", fresh)
	}
}
