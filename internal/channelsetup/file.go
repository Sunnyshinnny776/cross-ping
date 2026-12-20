package channelsetup

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const maxConfig = 1 << 20

var (
	errLink    = errors.New("Configuration is a symbolic link. Setup will not replace it or edit its target. Keep managing it manually or choose a private CROSS_PING_HOME.")
	errPrivate = errors.New("Use a private CROSS_PING_HOME and a regular, owner-only configuration file without links (0700 directory, 0600 file on macOS/Linux; private local NTFS on Windows).")
	errChanged = errors.New("Configuration changed or another setup is saving. Review the file and retry setup.")
	errWrite   = errors.New("Configuration not saved. Check directory permissions and free space, then retry setup.")
)

type snapshot struct {
	path          string
	dir, original os.FileInfo
	data          []byte
}

func load(home, name string, cfg any) (snapshot, error) {
	s := snapshot{path: filepath.Join(home, name)}
	if err := prepareHome(home); err != nil {
		return s, errPrivate
	}
	var err error
	if s.dir, err = os.Lstat(home); err != nil || !s.dir.IsDir() {
		return s, errPrivate
	}
	s.original, s.data, err = readPrivate(s.path)
	if err != nil {
		return s, err
	}
	if s.original != nil {
		// The worker accepts older files. Editing requires an unambiguous
		// object with no duplicate or unknown members, even inside peers.
		if !bytes.HasPrefix(bytes.TrimSpace(s.data), []byte("{")) || json.Unmarshal(s.data, cfg, json.RejectUnknownMembers(true)) != nil {
			return s, errors.New("Cannot safely edit this configuration. Check for invalid JSON, duplicate or unsupported fields and retry with a compatible version.")
		}
	}
	return s, nil
}

func readPrivate(path string) (os.FileInfo, []byte, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err == nil && st.Mode()&os.ModeSymlink != 0 {
		return nil, nil, errLink
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxConfig {
		return nil, nil, errPrivate
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, errPrivate
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(st, current) || !privateFile(f) {
		return nil, nil, errPrivate
	}
	data, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil || len(data) > maxConfig {
		return nil, nil, errPrivate
	}
	return current, data, nil
}

func (s snapshot) save(ctx context.Context, cfg any) error {
	home := filepath.Dir(s.path)
	if st, err := os.Lstat(home); err != nil || !os.SameFile(s.dir, st) || prepareHome(home) != nil {
		return errPrivate
	}
	lock, ok, err := store.TryFileLock(s.path + ".setup.lock")
	if err != nil || !ok {
		return errChanged
	}
	defer lock.Release()
	data, err := json.Marshal(cfg)
	if err != nil || len(data)+1 > maxConfig {
		return errors.New("Configuration too large. Reduce the number of peers and retry.")
	}
	tmp, err := os.CreateTemp(home, ".setup-*")
	if err != nil {
		return errWrite
	}
	defer os.Remove(tmp.Name())
	if !privateFile(tmp) {
		tmp.Close()
		return errPrivate
	}
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return errWrite
	}
	// Serialize setup writers and recheck edits made outside setup as
	// late as possible, after the interactive prompts and temporary write.
	st, current, err := readPrivate(s.path)
	if err != nil || (s.original == nil) != (st == nil) || st != nil && !os.SameFile(s.original, st) || !bytes.Equal(s.data, current) {
		return errChanged
	}
	if ctx.Err() != nil {
		return errCancel
	}
	if os.Rename(tmp.Name(), s.path) != nil {
		return errWrite
	}
	return nil
}
