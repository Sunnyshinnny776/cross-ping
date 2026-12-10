package attach

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"golang.org/x/sys/windows"
)

const shareManaged = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
const readDirAccess = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE

// Use one component relative to the verified parent. Callers inspect the
// resulting object before accepting it; reparse points are never followed.
func openAt(parent *os.File, name string, access, share, disposition, options uint32, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	if !validName(name) || !filepath.IsLocal(name) {
		return nil, os.ErrInvalid
	}
	child, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	defer runtime.KeepAlive(parent)
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(parent.Fd()), ObjectName: child,
		Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: sd}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	var result windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, &attrs, &result, nil, windows.FILE_ATTRIBUTE_NORMAL, share,
		disposition, options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			err = status.Errno()
		}
		return nil, &os.PathError{Op: "open attachment", Path: filepath.Join(parent.Name(), name), Err: err}
	}
	return os.NewFile(uintptr(h), filepath.Join(parent.Name(), name)), nil
}

func baseDir(path string, create bool) (*os.File, error) {
	return paths.OpenPrivateNTFSDir(path, create)
}

func openManaged(parent *os.File, name string, directory bool, disposition, access uint32) (*os.File, error) {
	opts := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		opts = windows.FILE_DIRECTORY_FILE
	}
	var sd *windows.SECURITY_DESCRIPTOR
	var err error
	if disposition != windows.FILE_OPEN {
		sd, err = paths.PrivateSecurityDescriptor()
		if err != nil {
			return nil, err
		}
	}
	share := uint32(shareManaged)
	if !directory {
		switch access {
		case windows.GENERIC_READ:
			// A private snapshot or replay is stable for this entire read.
			share = windows.FILE_SHARE_READ
		case windows.GENERIC_WRITE:
			share = 0
		}
	}
	f, err := openAt(parent, name, access|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL, share, disposition, opts, sd)
	if err != nil {
		return nil, err
	}
	if err := paths.CheckPrivate(f, directory); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func childDir(parent *os.File, name string, create bool) (*os.File, error) {
	disposition := uint32(windows.FILE_OPEN)
	if create {
		disposition = windows.FILE_OPEN_IF
	}
	return openManaged(parent, name, true, disposition, readDirAccess)
}

func newStage(parent *os.File, id string) (*os.File, string, error) {
	var nonce [8]byte
	rand.Read(nonce[:])
	name := fmt.Sprintf(".partial-%s-%x", id, nonce)
	f, err := openManaged(parent, name, true, windows.FILE_CREATE, readDirAccess|windows.DELETE)
	return f, name, err
}

func createFile(parent *os.File, name string) (*os.File, error) {
	return openManaged(parent, name, false, windows.FILE_CREATE, windows.GENERIC_WRITE)
}

func openPrivateFile(parent *os.File, name string) (*os.File, error) {
	return openManaged(parent, name, false, windows.FILE_OPEN, windows.GENERIC_READ)
}

func unlinkChild(parent *os.File, name string, directory bool) error {
	f, err := openManaged(parent, name, directory, windows.FILE_OPEN, windows.DELETE)
	if err != nil {
		return err
	}
	defer f.Close()
	return markDelete(f)
}

func markDelete(f *os.File) error {
	defer runtime.KeepAlive(f)
	var result windows.IO_STATUS_BLOCK
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	return windows.NtSetInformationFile(windows.Handle(f.Fd()), &result, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)), windows.FileDispositionInformationEx)
}

func batchModTime(parent *os.File, name string) (int64, error) {
	f, err := childDir(parent, name, false)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return info.ModTime().UnixMilli(), nil
}

// Rename the verified staging handle relative to the verified parent. A zero
// ReplaceIfExists field makes publication exclusive even across processes.
func finishBatch(parent, stage *os.File, temp, id string) error {
	defer runtime.KeepAlive(parent)
	defer runtime.KeepAlive(stage)
	check := func(name string) error {
		f, err := paths.OpenPrivateNTFSDir(filepath.Join(parent.Name(), name), false)
		if err != nil {
			return err
		}
		defer f.Close()
		opened, e1 := stage.Stat()
		current, e2 := f.Stat()
		if e1 != nil || e2 != nil || !os.SameFile(opened, current) {
			return errChanged
		}
		return nil
	}
	if err := check(temp); err != nil {
		return err
	}
	if err := renameChildHandle(parent, stage, id); err != nil {
		return err
	}
	// A renamed ancestor can make the absolute public path disagree even
	// though the relative rename succeeded. Roll back only our pinned batch.
	if err := check(id); err != nil {
		removeBatchContents(stage, inID.MatchString(id))
		_ = markDelete(stage)
		return err
	}
	return nil
}

// Rename relative to the parent and refuse to replace an existing name.
func renameChildHandle(parent, stage *os.File, id string) error {
	defer runtime.KeepAlive(parent)
	defer runtime.KeepAlive(stage)
	name, err := windows.UTF16FromString(id)
	if err != nil {
		return err
	}
	type renameInfo struct {
		Replace       uint32
		RootDirectory windows.Handle
		NameLength    uint32
		Name          [1]uint16
	}
	var header renameInfo
	offset := int(unsafe.Offsetof(header.Name))
	length := 2 * (len(name) - 1)
	buf := make([]byte, offset+length)
	data := (*renameInfo)(unsafe.Pointer(&buf[0]))
	data.RootDirectory = windows.Handle(parent.Fd())
	data.NameLength = uint32(length)
	copy(unsafe.Slice(&data.Name[0], len(name)-1), name)
	var ioStatus windows.IO_STATUS_BLOCK
	return windows.NtSetInformationFile(windows.Handle(stage.Fd()), &ioStatus, &buf[0], uint32(len(buf)), windows.FileRenameInformation)
}
