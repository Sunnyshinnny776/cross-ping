//go:build darwin || linux || windows

package attach

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

const Supported = true

// ReadSnapshot reads the verified private copy, never the caller's original
// file. Validate before giving any bytes to an upload request.
func ReadSnapshot(mid string, index int, path string, budget int64) ([]byte, error) {
	state, err := paths.StateDir()
	if err != nil {
		return nil, err
	}
	part := strconv.Itoa(index)
	name := filepath.Base(path)
	if !outID.MatchString(mid) || index < 0 || index >= MaxFiles || !validName(name) || budget < 0 || budget > MaxBytes ||
		path != filepath.Join(state, "attachments", mid, part, name) {
		return nil, errors.New("attachment_unavailable")
	}
	slot, err := openDirs(state, false, "attachments", mid, part)
	if err != nil {
		return nil, errors.New("attachment_unavailable")
	}
	defer slot.Close()
	f, err := openPrivateFile(slot, name)
	if err != nil {
		return nil, errors.New("attachment_unavailable")
	}
	defer f.Close()
	before, err := sourceStat(f, budget)
	if err != nil {
		return nil, err
	}
	actual, err := actualPath(f)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = copyStable(&buf, f, before, actual); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SaveDownloads makes the entire verified manifest visible at once. A restart
// after publication may reuse it only when every file matches Slack's bytes.
func SaveDownloads(day, mid string, files []Download, fetch func(string) (io.ReadCloser, error)) ([]string, error) {
	if !inID.MatchString(mid) || !validDay(day) || len(files) == 0 || len(files) > MaxFiles || fetch == nil {
		return nil, errors.New("invalid_file_list")
	}
	remaining := MaxBytes
	seen := map[string]bool{}
	for _, f := range files {
		if !fileID.MatchString(f.ID) || seen[f.ID] {
			return nil, errors.New("invalid_file_id")
		}
		if !validName(f.Name) {
			return nil, errors.New("invalid_attachment_name_or_directory")
		}
		if f.Size < 0 || f.Size > remaining {
			return nil, errors.New("attachment_too_large")
		}
		seen[f.ID] = true
		remaining -= f.Size
	}
	home, err := paths.Home()
	if err != nil {
		return nil, err
	}
	root, err := openDirs(home, true, "var", "attachments", day)
	if err != nil {
		return nil, errors.New("invalid_attachment_name_or_directory")
	}
	defer root.Close()
	batch, err := childDir(root, mid, false)
	temp := ""
	if errors.Is(err, os.ErrNotExist) {
		batch, temp, err = newStage(root, mid)
	}
	if err != nil {
		return nil, errors.New("invalid_attachment_name_or_directory")
	}
	defer batch.Close()
	defer func() {
		if temp != "" {
			removeBatch(root, temp, true)
		}
	}()
	if temp == "" {
		names, e := batch.ReadDir(-1)
		if e != nil || len(names) != len(files) {
			return nil, errors.New("invalid_attachment_name_or_directory")
		}
	}
	result := make([]string, 0, len(files))
	for _, f := range files {
		if err = downloadOne(batch, f, fetch, temp != ""); err != nil {
			return nil, err
		}
		result = append(result, filepath.Join(root.Name(), mid, f.ID, f.Name))
	}
	if temp != "" {
		if err = finishBatch(root, batch, temp, mid); err != nil {
			return nil, errors.New("cannot_save_attachment")
		}
		temp = ""
	} else {
		opened, e := batch.Stat()
		current, e2 := os.Lstat(filepath.Join(root.Name(), mid))
		if e != nil || e2 != nil || !os.SameFile(opened, current) {
			return nil, errors.New("invalid_attachment_name_or_directory")
		}
	}
	return result, nil
}

// DiscardDownloads removes a saved batch that was refused before any receipt could own it.
func DiscardDownloads(day, mid string) {
	home, err := paths.Home()
	if err != nil || !inID.MatchString(mid) || !validDay(day) {
		return
	}
	root, err := openDirs(home, false, "var", "attachments", day)
	if err != nil {
		return
	}
	defer root.Close()
	removeBatch(root, mid, true)
}

func downloadOne(batch *os.File, meta Download, fetch func(string) (io.ReadCloser, error), fresh bool) error {
	slot, err := childDir(batch, meta.ID, fresh)
	if err != nil {
		return errors.New("invalid_attachment_name_or_directory")
	}
	defer slot.Close()
	var file *os.File
	if fresh {
		file, err = createFile(slot, meta.Name)
	} else {
		file, err = openPrivateFile(slot, meta.Name)
	}
	if err != nil {
		return errors.New("invalid_attachment_name_or_directory")
	}
	defer file.Close()
	dest := io.Writer(file)
	checksum := sha256.New()
	if !fresh {
		dest = checksum
	}
	src, err := fetch(meta.ID)
	if err != nil {
		return err
	}
	n, err := io.Copy(dest, io.LimitReader(src, meta.Size+1))
	closeErr := src.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n != meta.Size {
		return errors.New("file_size_mismatch")
	}
	if fresh {
		return file.Close()
	}
	stat, err := sourceStat(file, meta.Size)
	if err != nil || stat.Size != meta.Size {
		return errors.New("file_size_mismatch")
	}
	name, err := actualPath(file)
	if err != nil {
		return errors.New("invalid_attachment_name_or_directory")
	}
	h := sha256.New()
	if err = copyStable(h, file, stat, name); err != nil || !bytes.Equal(checksum.Sum(nil), h.Sum(nil)) {
		return errors.New("file_size_mismatch")
	}
	return nil
}
