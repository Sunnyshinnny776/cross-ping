//go:build darwin || linux

package attach

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func usageDir(parent *os.File, name string) (*os.File, error) {
	base := unix.AT_FDCWD
	path := name
	if parent != nil {
		base = int(parent.Fd())
		path = filepath.Join(parent.Name(), name)
	}
	fd, err := unix.Openat(base, name, dirFlags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		f.Close()
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if st.Uid != uint32(os.Getuid()) || st.Mode&0077 != 0 {
		f.Close()
		return nil, fmt.Errorf("cannot inspect non-private attachment directory %s", path)
	}
	return f, nil
}

func usagePayload(dir *os.File, name string) (int64, bool, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, false, &os.PathError{Op: "stat", Path: filepath.Join(dir.Name(), name), Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return 0, false, nil
	}
	if st.Uid != uint32(os.Getuid()) || st.Mode&0077 != 0 {
		return 0, false, fmt.Errorf("cannot inspect non-private attachment %s", filepath.Join(dir.Name(), name))
	}
	return st.Size, true, nil
}
