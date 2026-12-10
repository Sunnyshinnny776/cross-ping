package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// NT distinguishes a file pending deletion from an access-control failure.
// Win32 CreateFile maps both to access denied on some Windows versions.
func openLockHandle(path string, access, disposition uint32) (windows.Handle, error) {
	base := filepath.Base(path)
	if !filepath.IsLocal(base) || base == "." || strings.TrimRight(base, ". ") != base {
		return 0, os.ErrInvalid
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	parent, err := windows.CreateFile(dir, windows.FILE_TRAVERSE, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(parent)
	name, err := windows.NewNTUnicodeString(base)
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: parent, ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	var result windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &attrs, &result, nil, windows.FILE_ATTRIBUTE_NORMAL, share,
		disposition, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err == windows.STATUS_DELETE_PENDING {
		return 0, errLockBusy
	}
	if status, ok := err.(windows.NTStatus); ok {
		return 0, status.Errno()
	}
	return h, err
}

func openLockFile(path string) (*os.File, error) {
	h, err := openLockHandle(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_OPEN_IF)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func lockFile(file *os.File) error {
	defer runtime.KeepAlive(file)
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{})
	if err == windows.ERROR_LOCK_VIOLATION {
		return errLockBusy
	}
	return err
}

func unlockFile(file *os.File) {
	defer runtime.KeepAlive(file)
	windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}

func sameFile(file *os.File, path string) (bool, error) {
	defer runtime.KeepAlive(file)
	current, err := openLockHandle(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_OPEN)
	if err == errLockBusy {
		return false, nil // deleted by another holder, with an older handle still open
	}
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(current)
	var opened, named windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &opened); err != nil {
		return false, err
	}
	if opened.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || opened.FileIndexHigh == 0 && opened.FileIndexLow == 0 {
		return false, os.ErrInvalid
	}
	if err := windows.GetFileInformationByHandle(current, &named); err != nil {
		return false, err
	}
	return opened.VolumeSerialNumber == named.VolumeSerialNumber && opened.FileIndexHigh == named.FileIndexHigh &&
		opened.FileIndexLow == named.FileIndexLow, nil
}
