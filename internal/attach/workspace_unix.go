//go:build darwin || linux

package attach

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func workspaceRoot(cwd string) (*os.File, error) {
	if !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd {
		return nil, os.ErrInvalid
	}
	fd, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "/")
	for _, name := range strings.Split(strings.TrimPrefix(cwd, "/"), "/") {
		if name == "" {
			continue
		}
		fd, err = unix.Openat(int(dir.Fd()), name, dirFlags, 0)
		path := filepath.Join(dir.Name(), name)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = os.NewFile(uintptr(fd), path)
	}
	return dir, nil
}

func workspaceDir(parent *os.File, name string, create, exclusive bool) (*os.File, error) {
	if create {
		err := unix.Mkdirat(int(parent.Fd()), name, 0777)
		if err != nil && (exclusive || !errors.Is(err, unix.EEXIST)) {
			return nil, err
		}
	}
	fd, err := unix.Openat(int(parent.Fd()), name, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

func workspaceFile(parent *os.File, name string, create bool) (*os.File, error) {
	flags := unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY
	if create {
		flags |= unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL
	} else {
		flags |= unix.O_RDONLY
	}
	fd, err := unix.Openat(int(parent.Fd()), name, flags, 0666)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
}

func workspaceVerify(parent, child *os.File, name string) error {
	parentAtPath, err := workspaceRoot(parent.Name())
	if err != nil {
		return err
	}
	defer parentAtPath.Close()
	current, err := workspaceDir(parentAtPath, name, false, false)
	if err != nil {
		return err
	}
	defer current.Close()
	got, err := current.Stat()
	if err != nil {
		return err
	}
	want, err := child.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) {
		return errChanged
	}
	return nil
}

func workspacePublish(parent, stage *os.File, temp, id string) error {
	if err := workspaceVerify(parent, stage, temp); err != nil {
		return err
	}
	if err := publish(parent, temp, id); err != nil {
		return err
	}
	return workspaceVerify(parent, stage, id)
}

func workspaceRemove(parent *os.File, name string, dir bool, want os.FileInfo) error {
	var f *os.File
	var err error
	if dir {
		f, err = workspaceDir(parent, name, false, false)
	} else {
		f, err = workspaceFile(parent, name, false)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(want, got) || !dir && (want.Size() != got.Size() || !want.ModTime().Equal(got.ModTime())) {
		return errChanged
	}
	return unlinkChild(parent, name, dir)
}
