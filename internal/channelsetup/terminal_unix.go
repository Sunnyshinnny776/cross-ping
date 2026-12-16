//go:build !windows

package channelsetup

import (
	"os"

	"golang.org/x/sys/unix"
)

var interrupts = []os.Signal{os.Interrupt, unix.SIGTERM, unix.SIGHUP, unix.SIGQUIT, unix.SIGTSTP}

func terminal(f *os.File) bool {
	t, err := unix.IoctlGetTermios(int(f.Fd()), getAttr)
	return err == nil && t.Lflag&unix.ICANON != 0 && t.Lflag&unix.ISIG != 0
}

func hide(f *os.File) (func() error, error) {
	fd := int(f.Fd())
	t, err := unix.IoctlGetTermios(fd, getAttr)
	if err != nil {
		return nil, err
	}
	hidden := *t
	hidden.Lflag &^= unix.ECHO | unix.ECHONL
	return func() error { return unix.IoctlSetTermios(fd, setAttr, t) }, unix.IoctlSetTermios(fd, setAttr, &hidden)
}
