package attach

import (
	"errors"
	"os"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"golang.org/x/sys/windows"
)

func usageDir(parent *os.File, name string) (*os.File, error) {
	if parent != nil {
		return childDir(parent, name, false)
	}
	f, err := baseDir(name, false)
	// OpenPrivateNTFSDir reports NtCreateFile failures as NT statuses.
	var status windows.NTStatus
	if errors.As(err, &status) {
		err = &os.PathError{Op: "open", Path: name, Err: status.Errno()}
	}
	return f, err
}

func usagePayload(dir *os.File, name string) (int64, bool, error) {
	f, err := openAt(dir, name, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL, shareManaged, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, false, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || info.NumberOfLinks != 1 {
		return 0, false, nil
	}
	if err := paths.CheckPrivate(f, false); err != nil {
		return 0, false, err
	}
	size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
	return int64(size), true, nil
}
