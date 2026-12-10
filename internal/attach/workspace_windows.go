package attach

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

// Open the registered directory one component at a time. Workspace ACLs are
// owned by the user and host; inspecting a workspace never changes its DACL.
func workspaceRoot(cwd string) (*os.File, error) {
	return walkWorkspace(cwd, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
}

func walkWorkspace(cwd string, share uint32) (*os.File, error) {
	if !filepath.IsAbs(cwd) || !allowedSourcePath(cwd) {
		return nil, os.ErrInvalid
	}
	cwd = filepath.Clean(cwd)
	root := filepath.VolumeName(cwd) + `\`
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	switch windows.GetDriveType(ptr) {
	case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE:
	default:
		return nil, errors.New("Workspace attachments require a local NTFS volume.")
	}
	const access = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES
	h, err := windows.CreateFile(ptr, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(h), root)
	var fs [32]uint16
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil {
		dir.Close()
		return nil, err
	}
	if !strings.EqualFold(windows.UTF16ToString(fs[:]), "NTFS") {
		dir.Close()
		return nil, errors.New("Workspace attachments require a local NTFS volume.")
	}
	if err := workspaceKind(dir, true); err != nil {
		dir.Close()
		return nil, err
	}
	tail := strings.TrimPrefix(cwd, root)
	if tail == "" {
		return dir, nil
	}
	for _, part := range strings.Split(tail, `\`) {
		f, err := openWorkspaceAt(dir, part, true, access, share, windows.FILE_OPEN)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = f
	}
	return dir, nil
}

func workspaceKind(f *os.File, dir bool) error {
	defer runtime.KeepAlive(f)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir ||
		info.FileIndexHigh == 0 && info.FileIndexLow == 0 || !dir && info.NumberOfLinks != 1 {
		return os.ErrInvalid
	}
	return nil
}

func openWorkspaceAt(parent *os.File, name string, dir bool, access, share, disposition uint32) (*os.File, error) {
	options := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if dir {
		options = windows.FILE_DIRECTORY_FILE
	}
	// A nil security descriptor on creation inherits the workspace's ACL.
	f, err := openAt(parent, name, access|windows.FILE_READ_ATTRIBUTES, share, disposition, options, nil)
	if err != nil {
		return nil, err
	}
	if err := workspaceKind(f, dir); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func workspaceDir(parent *os.File, name string, create, exclusive bool) (*os.File, error) {
	disposition := uint32(windows.FILE_OPEN)
	access := uint32(readDirAccess)
	if exclusive {
		disposition = windows.FILE_CREATE
		access |= windows.DELETE
	} else if create {
		disposition = windows.FILE_OPEN_IF
	}
	return openWorkspaceAt(parent, name, true, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, disposition)
}

func workspaceFile(parent *os.File, name string, create bool) (*os.File, error) {
	if create {
		return openWorkspaceAt(parent, name, false, windows.GENERIC_WRITE, 0, windows.FILE_CREATE)
	}
	return openWorkspaceAt(parent, name, false, windows.GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN)
}

// Reopen the public parent without traversing junctions and check that its
// child still names the pinned object.
func workspaceVerify(parent, stage *os.File, name string) error {
	p, err := walkWorkspace(parent.Name(), shareManaged)
	if err != nil {
		return err
	}
	defer p.Close()
	want, err := stage.Stat()
	if err != nil {
		return err
	}
	c, err := openWorkspaceAt(p, name, want.IsDir(), windows.FILE_READ_ATTRIBUTES, shareManaged, windows.FILE_OPEN)
	if err != nil {
		return err
	}
	defer c.Close()
	got, err := c.Stat()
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
	if err := renameChildHandle(parent, stage, id); err != nil {
		if status, ok := err.(windows.NTStatus); ok {
			return status.Errno()
		}
		return err
	}
	return workspaceVerify(parent, stage, id)
}

func workspaceRemove(parent *os.File, name string, dir bool, want os.FileInfo) error {
	f, err := openWorkspaceAt(parent, name, dir, windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN)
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
	return markDelete(f)
}
