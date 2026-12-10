//go:build darwin || linux || windows

package attach

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

type scope struct {
	home, state, cwd os.FileInfo
	homePath         string
}

// relativeTo checks actual ancestor directory identities. This handles component
// boundaries, alternate volume spellings, and case-sensitive or insensitive mounts.
func relativeTo(path string, root os.FileInfo) (string, error) {
	rel := filepath.Base(path)
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		info, err := pathInfo(dir)
		if err != nil {
			return "", err
		}
		if os.SameFile(info, root) {
			return rel, nil
		}
		if dir == filepath.Dir(dir) {
			return "", nil
		}
		rel = filepath.Join(filepath.Base(dir), rel)
	}
}

func actualPath(f *os.File) (string, error) {
	name, err := handlePath(f)
	if err == nil && filepath.IsAbs(name) {
		opened, e := f.Stat()
		current, e2 := pathInfo(name)
		if e == nil && e2 == nil && os.SameFile(opened, current) {
			return name, nil
		}
	}
	return "", errors.New("Could not verify the opened attachment path.")
}

func (s scope) authorize(r SnapshotRequest, f *os.File, actual string) error {
	rel, err := relativeTo(actual, s.state)
	if err != nil {
		return err
	}
	if rel != "" {
		return errPrivate
	}
	rel, err = relativeTo(actual, s.home)
	if err != nil {
		return err
	}
	if rel != "" {
		parts := strings.Split(rel, string(filepath.Separator))
		if r.Source == "external" || len(parts) != 6 || parts[0] != "var" || parts[1] != "attachments" || !validDay(parts[2]) ||
			!inID.MatchString(parts[3]) || !fileID.MatchString(parts[4]) || !validName(parts[5]) {
			return errPrivate
		}
		if r.ReceivedBy == nil {
			return errPrivate
		}
		recipient, saved, ok, err := r.ReceivedBy(parts[3])
		if err != nil {
			return errors.New("Could not read the attachment receipt.")
		}
		if ok && recipient == r.SenderSession {
			for _, path := range saved {
				if path != actual && path != filepath.Join(s.homePath, rel) {
					continue
				}
				parent, e := openDirs(s.homePath, false, parts[:5]...)
				if e != nil {
					return errPrivate
				}
				defer parent.Close()
				check, e := openPrivateFile(parent, parts[5])
				if e != nil {
					return errPrivate
				}
				defer check.Close()
				st, e := check.Stat()
				original, e2 := f.Stat()
				if e == nil && e2 == nil && os.SameFile(st, original) {
					return nil
				}
			}
		}
		return errors.New("Only the original recipient can forward its saved attachment.")
	}
	if r.Source == "external" {
		return nil
	}
	rel, err = relativeTo(actual, s.cwd)
	if err != nil {
		return err
	}
	if rel == "" {
		return errOutside
	}
	return nil
}

// Both observations and the bounded read refer to the original descriptor.
func copyStable(dst io.Writer, src *os.File, before sourceStamp, actual string) error {
	n, err := io.Copy(dst, io.LimitReader(src, before.Size+1))
	if err != nil {
		return err
	}
	after, err := sourceStat(src, MaxBytes)
	if err != nil || n != before.Size || before != after {
		return errChanged
	}
	name, err := actualPath(src)
	if err != nil || name != actual {
		return errChanged
	}
	return nil
}

func (s scope) snapshotOne(r SnapshotRequest, path string, stage *os.File, index int, budget int64) (SnapshotFile, error) {
	name := filepath.Base(path)
	if path == "" || strings.IndexFunc(path, unicode.IsControl) >= 0 || !validName(name) || !allowedSourcePath(path) {
		return SnapshotFile{}, errors.New("Invalid attachment path or filename.")
	}
	if !filepath.IsAbs(path) {
		if r.Source == "external" {
			return SnapshotFile{}, errors.New("Use an absolute path with share_files.")
		}
		path = r.SenderCwd + string(filepath.Separator) + path
	}
	src, err := openSource(path)
	if err != nil {
		return SnapshotFile{}, errors.New("Could not open the attachment.")
	}
	defer src.Close()
	before, err := sourceStat(src, budget)
	if err != nil {
		return SnapshotFile{}, err
	}
	actual, err := actualPath(src)
	if err != nil {
		return SnapshotFile{}, err
	}
	if err = s.authorize(r, src, actual); err != nil {
		return SnapshotFile{}, err
	}
	if r.CheckFile != nil {
		if err = r.CheckFile(before.Size); err != nil {
			return SnapshotFile{}, err
		}
	}
	slot, err := childDir(stage, strconv.Itoa(index), true)
	if err != nil {
		return SnapshotFile{}, err
	}
	defer slot.Close()
	dest, err := createFile(slot, name)
	if err != nil {
		return SnapshotFile{}, err
	}
	err = copyStable(dest, src, before, actual)
	closeErr := dest.Close()
	if err != nil {
		return SnapshotFile{}, err
	}
	if closeErr != nil {
		return SnapshotFile{}, closeErr
	}
	return SnapshotFile{Name: name, Size: before.Size}, nil
}

func Snapshot(r SnapshotRequest) ([]SnapshotFile, error) {
	if !outID.MatchString(r.MessageID) || !sessionID.MatchString(r.SenderSession) || strings.Trim(r.SenderSession, ".") == "" {
		return nil, errors.New("Invalid attachment message or sender identity.")
	}
	if len(r.Paths) < 1 || len(r.Paths) > MaxFiles {
		return nil, errors.New("Provide one to eight attachment file paths.")
	}
	if r.Source == "" {
		r.Source = "cwd"
	}
	if r.Source != "cwd" && r.Source != "external" {
		return nil, errors.New("Unknown attachment source.")
	}
	var s scope
	var err error
	if r.Source == "cwd" {
		if !filepath.IsAbs(r.SenderCwd) || !allowedSourcePath(r.SenderCwd) {
			return nil, errors.New("The sending session needs a working directory.")
		}
		s.cwd, err = pathInfo(r.SenderCwd)
		if err != nil || !s.cwd.IsDir() {
			return nil, errors.New("Could not verify the sending session's working directory.")
		}
	}
	s.homePath, err = paths.Home()
	if err != nil {
		return nil, err
	}
	home, err := baseDir(s.homePath, true)
	if err != nil {
		return nil, err
	}
	defer home.Close()
	s.home, err = home.Stat()
	if err != nil {
		return nil, err
	}
	statePath, err := paths.StateDir()
	if err != nil {
		return nil, err
	}
	state, err := baseDir(statePath, true)
	if err != nil {
		return nil, err
	}
	defer state.Close()
	s.state, err = state.Stat()
	if err != nil {
		return nil, err
	}
	root, err := childDir(state, "attachments", true)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	stage, temp, err := newStage(root, r.MessageID)
	if err != nil {
		return nil, err
	}
	defer stage.Close()
	defer func() {
		if temp != "" {
			removeBatch(root, temp, false)
		}
	}()
	files := make([]SnapshotFile, 0, len(r.Paths))
	remaining := MaxBytes
	for i, path := range r.Paths {
		file, err := s.snapshotOne(r, path, stage, i, remaining)
		if err != nil {
			return nil, err
		}
		file.Path = filepath.Join(root.Name(), r.MessageID, strconv.Itoa(i), file.Name)
		files = append(files, file)
		remaining -= file.Size
	}
	if err = finishBatch(root, stage, temp, r.MessageID); err != nil {
		return nil, errors.New("Could not publish the attachment batch.")
	}
	temp = ""
	return files, nil
}
