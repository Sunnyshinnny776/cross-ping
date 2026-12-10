package attach

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func handlePath(f *os.File) (string, error) {
	path, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(path, " (deleted)") {
		return "", errors.New("The opened attachment has been removed.")
	}
	return path, nil
}

func publish(parent *os.File, stage, id string) error {
	return unix.Renameat2(int(parent.Fd()), stage, int(parent.Fd()), id, unix.RENAME_NOREPLACE)
}
