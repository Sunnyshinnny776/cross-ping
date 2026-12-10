package attach

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

func handlePath(f *os.File) (string, error) {
	var buf [unix.PathMax]byte
	raw, err := f.SyscallConn()
	if err != nil {
		return "", err
	}
	var errno unix.Errno
	err = raw.Control(func(fd uintptr) {
		_, _, errno = unix.Syscall(unix.SYS_FCNTL, fd, unix.F_GETPATH, uintptr(unsafe.Pointer(&buf[0])))
	})
	if err != nil {
		return "", err
	}
	if errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(buf[:]), nil
}

func publish(parent *os.File, stage, id string) error {
	return unix.RenameatxNp(int(parent.Fd()), stage, int(parent.Fd()), id, unix.RENAME_EXCL)
}
