//go:build !windows

package paths

import (
	"fmt"
	"os"
	"syscall"
)

// Prepare creates dir if needed and rejects it unless it is a real directory owned by the current
// user; on POSIX it is created 0700 and wider modes are tightened to 0700.
func Prepare(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		// MkdirAll also fails when dir exists but is not a directory; check reports that case.
		if _, statErr := os.Lstat(dir); statErr != nil {
			return fmt.Errorf("couldn't create %s: %w", dir, err)
		}
	}
	return check(dir)
}

func check(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("couldn't inspect %s: %w", dir, err)
	}
	if !info.IsDir() {
		return notDirectory(dir) // a symbolic link is not a directory here
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		return notOwned(dir)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("couldn't restrict %s to its owner: %w", dir, err)
		}
	}
	return nil
}
