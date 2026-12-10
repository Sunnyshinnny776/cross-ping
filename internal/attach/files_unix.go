//go:build darwin || linux

package attach

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"golang.org/x/sys/unix"
)

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Every managed component is opened relative to an already verified directory.
// Keep the descriptor until the operation (including publication or removal) ends.
func ownedDir(fd int, path string) (*os.File, error) {
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Getuid()) {
		f.Close()
		return nil, errors.New("Attachment directory is not owned by the current user.")
	}
	if st.Mode&0777 != 0700 {
		if err := f.Chmod(0700); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

func baseDir(path string, create bool) (*os.File, error) {
	if create {
		if err := paths.Prepare(path); err != nil {
			return nil, err
		}
	}
	fd, err := unix.Open(path, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	return ownedDir(fd, path)
}

func childDir(parent *os.File, name string, create bool) (*os.File, error) {
	if create {
		if err := unix.Mkdirat(int(parent.Fd()), name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return nil, err
		}
	}
	fd, err := unix.Openat(int(parent.Fd()), name, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	return ownedDir(fd, filepath.Join(parent.Name(), name))
}

func newStage(parent *os.File, id string) (*os.File, string, error) {
	var nonce [8]byte
	rand.Read(nonce[:])
	name := fmt.Sprintf(".partial-%s-%x", id, nonce)
	if err := unix.Mkdirat(int(parent.Fd()), name, 0700); err != nil {
		return nil, "", err
	}
	dir, err := childDir(parent, name, false)
	if err != nil {
		_ = unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		return nil, "", err
	}
	return dir, name, nil
}

func createFile(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

// Check that the published directory still names the verified batch, including
// when a parent directory was renamed during the copy.
func finishBatch(parent, stage *os.File, temp, id string) error {
	info, err := stage.Stat()
	if err != nil {
		return err
	}
	check := func(name string) error {
		target, err := os.Lstat(filepath.Join(parent.Name(), name))
		if err != nil || !os.SameFile(info, target) {
			return errChanged
		}
		return nil
	}
	if err = check(temp); err != nil {
		return err
	}
	if err = publish(parent, temp, id); err != nil {
		return err
	}
	return check(id)
}

func unlinkChild(parent *os.File, name string, directory bool) error {
	flags := 0
	if directory {
		flags = unix.AT_REMOVEDIR
	}
	return unix.Unlinkat(int(parent.Fd()), name, flags)
}

func batchModTime(parent *os.File, name string) (int64, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Getuid()) {
		return 0, os.ErrInvalid
	}
	return time.Unix(st.Mtim.Sec, st.Mtim.Nsec).UnixMilli(), nil
}
