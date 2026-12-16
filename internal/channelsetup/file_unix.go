//go:build !windows

package channelsetup

import (
	"os"
	"syscall"
)

func prepareHome(home string) error {
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(home)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return errPrivate
	}
	return nil
}

func privateFile(f *os.File) bool {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		return false
	}
	sys := st.Sys().(*syscall.Stat_t)
	return sys.Uid == uint32(os.Getuid()) && sys.Nlink == 1
}
