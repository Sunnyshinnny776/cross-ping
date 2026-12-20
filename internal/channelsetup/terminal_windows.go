package channelsetup

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

var interrupts = []os.Signal{os.Interrupt, syscall.SIGTERM}

func terminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

func hide(f *os.File) (func() error, error) {
	h := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, err
	}
	hidden := (mode | windows.ENABLE_LINE_INPUT | windows.ENABLE_PROCESSED_INPUT) &^ windows.ENABLE_ECHO_INPUT
	return func() error { return windows.SetConsoleMode(h, mode) }, windows.SetConsoleMode(h, hidden)
}
