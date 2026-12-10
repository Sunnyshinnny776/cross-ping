//go:build darwin || linux

package attach

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func allowedSourcePath(string) bool { return true }

func openSource(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
}

func pathInfo(path string) (os.FileInfo, error) { return os.Stat(path) }

func openPrivateFile(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name))
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0077 != 0 || st.Nlink != 1 || st.Uid != uint32(os.Getuid()) {
		f.Close()
		return nil, errors.New("Invalid private attachment.")
	}
	return f, nil
}

type sourceStamp struct {
	Size              int64
	modified, changed unix.Timespec
}

func sourceStat(f *os.File, budget int64) (sourceStamp, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return sourceStamp{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return sourceStamp{}, errors.New("Choose a regular file as the attachment.")
	}
	if st.Nlink == 0 {
		return sourceStamp{}, errors.New("The opened attachment has been removed.")
	}
	if st.Nlink > 1 {
		return sourceStamp{}, errors.New("This version cannot verify files with multiple hard links.")
	}
	if st.Size < 0 || st.Size > budget {
		return sourceStamp{}, errors.New("Attachments must total at most 32 MiB.")
	}
	return sourceStamp{st.Size, st.Mtim, st.Ctim}, nil
}
