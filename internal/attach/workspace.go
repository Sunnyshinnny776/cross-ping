//go:build darwin || linux || windows

package attach

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

type workspaceCopy struct {
	id, name            string
	data                []byte
	stageDir, stageFile os.FileInfo // set only after exclusive creation
}

var errWorkspaceEdited = errors.New("The workspace copy differs from the received attachment; existing files were kept.")

// SaveToWorkspace materializes an already authorized receipt in the receiver's
// registered working directory. All paths in saved come from that receipt.
func SaveToWorkspace(cwd, messageID string, saved []string) ([]string, error) {
	if !inID.MatchString(messageID) || len(saved) == 0 || len(saved) > MaxFiles {
		return nil, errors.New("Invalid received attachment manifest.")
	}
	home, err := paths.Home()
	if err != nil {
		return nil, err
	}
	batch, err := readReceivedCopies(home, messageID, saved)
	if err != nil {
		return nil, err
	}

	work, err := workspaceRoot(cwd)
	if err != nil {
		return nil, err
	}
	defer work.Close()
	if err = checkWorkspaceRoot(work, home); err != nil {
		return nil, err
	}
	inbox, err := workspaceDir(work, ".crossping-inbox", true, false)
	if err != nil {
		return nil, err
	}
	defer inbox.Close()
	if err = checkWorkspaceRoot(inbox, home); err != nil {
		return nil, err
	}
	target, err := workspaceDir(inbox, messageID, false, false)
	if err == nil {
		defer target.Close()
		return existingWorkspaceCopy(inbox, target, messageID, batch)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	var nonce [12]byte
	rand.Read(nonce[:])
	temp := fmt.Sprintf(".partial-%x", nonce)
	stage, err := workspaceDir(inbox, temp, true, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if temp != "" {
			discardWorkspaceStage(inbox, stage, temp, batch)
		} else {
			stage.Close()
		}
	}()
	for i := range batch {
		if err := writeWorkspaceFile(stage, &batch[i]); err != nil {
			return nil, err
		}
	}
	if err := workspacePublish(inbox, stage, temp, messageID); err != nil {
		// Another call may have already published this complete batch. Verify
		// its contents exactly as in an ordinary retry.
		target, openErr := workspaceDir(inbox, messageID, false, false)
		if openErr != nil {
			return nil, err
		}
		defer target.Close()
		return existingWorkspaceCopy(inbox, target, messageID, batch)
	}
	temp = ""
	result := make([]string, 0, len(batch))
	for _, f := range batch {
		result = append(result, filepath.Join(inbox.Name(), messageID, f.id, f.name))
	}
	return result, nil
}

func checkWorkspaceRoot(dir *os.File, privateHome string) error {
	actual, err := actualPath(dir)
	if err != nil {
		return err
	}
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	userInfo, err := pathInfo(userHome)
	if err != nil {
		return err
	}
	volumeRoot := filepath.VolumeName(actual) + string(filepath.Separator)
	rootInfo, err := pathInfo(volumeRoot)
	if err != nil {
		return err
	}
	if os.SameFile(info, rootInfo) || os.SameFile(info, userInfo) {
		return errors.New("Choose a project working directory before saving attachments.")
	}
	state, err := paths.StateDir()
	if err != nil {
		return err
	}
	for _, p := range []string{privateHome, state} {
		protected, err := pathInfo(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		rel, err := relativeTo(actual, protected)
		if err != nil {
			return err
		}
		if rel != "" || os.SameFile(info, protected) {
			return errPrivate
		}
	}
	return nil
}

func readReceivedCopies(home, messageID string, saved []string) ([]workspaceCopy, error) {
	remaining := MaxBytes
	var batch []workspaceCopy
	seen := map[string]bool{}
	day := ""
	base := filepath.Join(home, "var", "attachments")
	for _, path := range saved {
		rel, err := filepath.Rel(base, path)
		parts := strings.Split(rel, string(filepath.Separator))
		if err != nil || len(parts) != 4 || !validDay(parts[0]) || parts[1] != messageID || !fileID.MatchString(parts[2]) || seen[parts[2]] || !validName(parts[3]) || path != filepath.Join(base, rel) || day != "" && day != parts[0] {
			return nil, errors.New("Invalid archived attachment path in receipt.")
		}
		day = parts[0]
		seen[parts[2]] = true
		dir, err := openDirs(home, false, "var", "attachments", day, messageID, parts[2])
		if err != nil {
			return nil, err
		}
		src, err := openPrivateFile(dir, parts[3])
		dir.Close()
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		err = readStableCopy(src, &buf, remaining)
		src.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(buf.Len())
		batch = append(batch, workspaceCopy{id: parts[2], name: parts[3], data: buf.Bytes()})
	}
	return batch, nil
}

func readStableCopy(f *os.File, w io.Writer, budget int64) error {
	st, err := sourceStat(f, budget)
	if err != nil {
		return err
	}
	name, err := actualPath(f)
	if err != nil {
		return err
	}
	return copyStable(w, f, st, name)
}

func writeWorkspaceFile(stage *os.File, f *workspaceCopy) error {
	dir, err := workspaceDir(stage, f.id, true, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	f.stageDir, err = dir.Stat()
	if err != nil {
		return err
	}
	out, err := workspaceFile(dir, f.name, true)
	if err != nil {
		return err
	}
	_, err = out.Write(f.data)
	var statErr error
	f.stageFile, statErr = out.Stat()
	closeErr := out.Close()
	if statErr != nil {
		return statErr
	}
	if err != nil {
		return err
	}
	return closeErr
}

func existingWorkspaceCopy(inbox, target *os.File, id string, batch []workspaceCopy) ([]string, error) {
	entries, err := target.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	if len(entries) != len(batch) {
		return nil, errWorkspaceEdited
	}
	result := make([]string, 0, len(batch))
	for _, f := range batch {
		dir, err := workspaceDir(target, f.id, false, false)
		if err != nil {
			return nil, errWorkspaceEdited
		}
		names, err := dir.Readdirnames(2)
		if err != nil || len(names) != 1 || names[0] != f.name {
			dir.Close()
			return nil, errWorkspaceEdited
		}
		src, err := workspaceFile(dir, f.name, false)
		dir.Close()
		if err != nil {
			return nil, errWorkspaceEdited
		}
		hash := sha256.New()
		err = readStableCopy(src, hash, int64(len(f.data)))
		src.Close()
		expected := sha256.Sum256(f.data)
		if err != nil || !slices.Equal(hash.Sum(nil), expected[:]) {
			return nil, errWorkspaceEdited
		}
		result = append(result, filepath.Join(target.Name(), f.id, f.name))
	}
	if err := workspaceVerify(inbox, target, id); err != nil {
		return nil, err
	}
	return result, nil
}

func discardWorkspaceStage(inbox, stage *os.File, temp string, batch []workspaceCopy) {
	// Publication can succeed before the final path check fails. Never clean
	// through a handle that no longer belongs to the temporary name.
	if err := workspaceVerify(inbox, stage, temp); err != nil {
		stage.Close()
		return
	}
	for _, f := range batch {
		if f.stageDir == nil {
			continue
		}
		if f.stageFile != nil {
			dir, err := workspaceDir(stage, f.id, false, false)
			if err != nil {
				continue
			}
			if st, err := dir.Stat(); err == nil && os.SameFile(st, f.stageDir) {
				_ = workspaceRemove(dir, f.name, false, f.stageFile)
			}
			dir.Close()
		}
		_ = workspaceRemove(stage, f.id, true, f.stageDir)
	}
	st, err := stage.Stat()
	stage.Close()
	if err == nil {
		_ = workspaceRemove(inbox, temp, true, st)
	}
}
