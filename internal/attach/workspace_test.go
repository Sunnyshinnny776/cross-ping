//go:build darwin || linux || windows

package attach

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func workspaceFixture(t *testing.T) (cwd, id string, saved []string) {
	t.Helper()
	e := testenv.New(t)
	work := filepath.Join(e.Root, "project")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	work, err := filepath.EvalSymlinks(work)
	if err != nil {
		t.Fatal(err)
	}
	id = "s" + strings.Repeat("7", 40)
	files := []Download{{"F1", "same.csv", 3}, {"F2", "same.csv", 3}}
	saved, err = SaveDownloads("2026-12-04", id, files, func(fid string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(fid + "\n")), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return work, id, saved
}

func TestWorkspaceCopyAndRetry(t *testing.T) {
	work, id, saved := workspaceFixture(t)
	if _, err := os.Stat(filepath.Join(work, ".crossping-inbox")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("receipt alone should not create workspace files", err)
	}
	got, err := SaveToWorkspace(work, id, saved)
	if err != nil {
		t.Fatal(err)
	}
	for i, fid := range []string{"F1", "F2"} {
		expected := filepath.Join(work, ".crossping-inbox", id, fid, "same.csv")
		if len(got) != 2 || got[i] != expected {
			t.Fatalf("unexpected workspace paths: %v", got)
		}
		b, err := os.ReadFile(expected)
		if err != nil || string(b) != fid+"\n" {
			t.Fatalf("%q: %v", b, err)
		}
		src, err := os.Stat(saved[i])
		if err != nil {
			t.Fatal(err)
		}
		dst, err := os.Stat(got[i])
		if err != nil || os.SameFile(src, dst) {
			t.Fatalf("expected an independent copy: %v", err)
		}
	}
	again, err := SaveToWorkspace(work, id, saved)
	if err != nil || !slices.Equal(again, got) {
		t.Fatal("repeated save", again, err)
	}
	// Changes to an existing copy stay intact even if they have the same byte count.
	if err := os.WriteFile(got[1], []byte("mod"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = SaveToWorkspace(work, id, saved); !errors.Is(err, errWorkspaceEdited) {
		t.Fatal("expected edited-copy conflict", err)
	}
	for f, want := range map[string]string{got[1]: "mod", saved[1]: "F2\n"} {
		b, err := os.ReadFile(f)
		if err != nil || string(b) != want {
			t.Fatalf("%q: %q %v", f, b, err)
		}
	}
}

func TestWorkspaceRejectsExtraEntries(t *testing.T) {
	work, id, saved := workspaceFixture(t)
	dest, err := SaveToWorkspace(work, id, saved)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(filepath.Dir(dest[0]), "extra")
	if err := os.WriteFile(file, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveToWorkspace(work, id, saved); !errors.Is(err, errWorkspaceEdited) {
		t.Fatalf("extra leaf: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, ".crossping-inbox", id, "extra"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveToWorkspace(work, id, saved); !errors.Is(err, errWorkspaceEdited) {
		t.Fatalf("extra slot: %v", err)
	}
}

func TestWorkspaceValidatesAllSourcesBeforeWriting(t *testing.T) {
	work, id, saved := workspaceFixture(t)
	root := filepath.Join(work, ".crossping-inbox")
	for _, list := range [][]string{
		{saved[0], filepath.Join(work, "other.csv")},
		{saved[0], strings.Replace(saved[1], id, "s"+strings.Repeat("0", 40), 1)},
		{saved[0], saved[0]},
		{saved[0], filepath.Join(filepath.Dir(saved[1]), "missing")},
	} {
		if _, err := SaveToWorkspace(work, id, list); err == nil {
			t.Fatalf("accepted receipt paths %q", list)
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created workspace for incomplete receipt: %v", err)
		}
	}
}

func TestWorkspaceRejectsPrivateAndBroadCwd(t *testing.T) {
	work, id, saved := workspaceFixture(t)
	user, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Dir(saved[0])
	for _, cwd := range []string{filepath.VolumeName(work) + string(filepath.Separator), user, private} {
		physical, err := filepath.EvalSymlinks(cwd)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := SaveToWorkspace(physical, id, saved); err == nil {
			t.Errorf("accepted workspace %q", physical)
		}
	}
}

func TestWorkspaceConcurrentSaves(t *testing.T) {
	work, id, saved := workspaceFixture(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	success := make(chan bool, 4)
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; _, err := SaveToWorkspace(work, id, saved); success <- err == nil }()
	}
	close(start)
	wg.Wait()
	close(success)
	published := false
	for s := range success {
		published = published || s
	}
	if !published {
		t.Fatal("no caller published the receipt")
	}
	if _, err := SaveToWorkspace(work, id, saved); err != nil {
		t.Fatal("retry after convergence", err)
	}
	list, err := os.ReadDir(filepath.Join(work, ".crossping-inbox"))
	if err != nil || len(list) != 1 || list[0].Name() != id {
		t.Fatalf("stray staging files: %v %v", list, err)
	}
}

func TestWorkspaceCleanupKeepsReplacedFileAndPublishedBatch(t *testing.T) {
	work, _, _ := workspaceFixture(t)
	root, err := workspaceRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	stage, err := workspaceDir(root, ".partial-test", true, true)
	if err != nil {
		t.Fatal(err)
	}
	batch := []workspaceCopy{{id: "F1", name: "file", data: []byte("test")}}
	if err = writeWorkspaceFile(stage, &batch[0]); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stage.Name(), "F1", "file")
	if err := os.WriteFile(path, []byte("edited after write"), 0600); err != nil {
		t.Fatal(err)
	}
	discardWorkspaceStage(root, stage, ".partial-test", batch)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, []byte("edited after write")) {
		t.Fatalf("removed edited staging file: %q %v", got, err)
	}

	stage, err = workspaceDir(root, ".partial-second", true, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeWorkspaceFile(stage, &batch[0]); err != nil {
		t.Fatal(err)
	}
	if err = workspacePublish(root, stage, ".partial-second", "published"); err != nil {
		t.Fatal(err)
	}
	discardWorkspaceStage(root, stage, ".partial-second", batch)
	got, err := os.ReadFile(filepath.Join(work, "published", "F1", "file"))
	if err != nil || string(got) != "test" {
		t.Fatal("touched already published batch", err)
	}
}
