package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Prepare opens each component relative to its checked parent. The explicit,
// inheritable DACL applies at creation, including to intermediate directories.
func Prepare(dir string) error {
	h, err := openDir(dir, true, false)
	if err != nil {
		return err
	}
	return windows.CloseHandle(h)
}

// OpenPrivateNTFSDir returns the verified directory handle on a local NTFS
// drive. With create=false, opening an absent component leaves the disk alone.
func OpenPrivateNTFSDir(dir string, create bool) (*os.File, error) {
	h, err := openDir(dir, create, true)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), dir), nil
}

func privateSecurity() (*windows.SID, *windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	sid := user.User.Sid
	sddl := "O:" + sid.String() + "D:P(A;OICI;FA;;;" + sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	private, err := windows.SecurityDescriptorFromString(sddl)
	return sid, private, err
}

func openDir(dir string, create, localNTFS bool) (windows.Handle, error) {
	if dir == "" {
		return 0, fmt.Errorf("empty directory path")
	}
	dir, err := absolute(dir)
	if err != nil {
		return 0, err
	}
	sid, private, err := privateSecurity()
	if err != nil {
		return 0, err
	}
	home, err := Home()
	if err != nil {
		return 0, err
	}
	state, err := StateDir()
	if err != nil {
		return 0, err
	}
	volume := filepath.VolumeName(dir)
	root := volume + `\`
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return 0, err
	}
	finalAccess := uint32(0)
	if localNTFS {
		drive := windows.GetDriveType(p)
		if len(volume) != 2 || volume[1] != ':' || (drive != windows.DRIVE_FIXED && drive != windows.DRIVE_REMOVABLE) {
			return 0, fmt.Errorf("attachments require a local NTFS volume")
		}
		finalAccess = windows.FILE_LIST_DIRECTORY
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	const traverse = windows.FILE_READ_ATTRIBUTES | windows.FILE_TRAVERSE
	access := uint32(traverse)
	tail := strings.TrimPrefix(dir[len(volume):], `\`)
	managed := strings.EqualFold(root, home) || strings.EqualFold(root, state) || tail == ""
	if managed {
		access |= windows.READ_CONTROL
	}
	if tail == "" {
		access |= finalAccess
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, fmt.Errorf("couldn't open %s: %w", root, err)
	}
	defer func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}()
	var flags uint32
	var fs [32]uint16
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, &fs[0], uint32(len(fs))); err != nil {
		return 0, fmt.Errorf("couldn't inspect the volume for %s: %w", dir, err)
	}
	if localNTFS && !strings.EqualFold(windows.UTF16ToString(fs[:]), "NTFS") {
		return 0, fmt.Errorf("attachments require a local NTFS volume")
	}
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return 0, fmt.Errorf("%s requires a volume with persistent ACLs", dir)
	}
	current := root
	if err := checkDirectory(h, root, managed, sid); err != nil {
		return 0, err
	}
	var components []string
	if tail != "" {
		components = strings.Split(tail, `\`)
	}
	disposition := uint32(windows.FILE_OPEN)
	if create {
		disposition = windows.FILE_OPEN_IF
	}
	for _, component := range components {
		if !filepath.IsLocal(component) || strings.TrimRight(component, ". ") != component {
			return 0, fmt.Errorf("invalid Windows directory component %q", component)
		}
		name, err := windows.NewNTUnicodeString(component)
		if err != nil {
			return 0, err
		}
		current = filepath.Join(current, component)
		access = traverse | windows.SYNCHRONIZE
		managed = managed || strings.EqualFold(current, home) || strings.EqualFold(current, state) || current == dir
		if managed {
			access |= windows.READ_CONTROL
		}
		if current == dir {
			access |= finalAccess
		}
		attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: h, ObjectName: name,
			Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: private}
		attrs.Length = uint32(unsafe.Sizeof(attrs))
		var next windows.Handle
		var result windows.IO_STATUS_BLOCK
		err = windows.NtCreateFile(&next, access, &attrs, &result, nil, windows.FILE_ATTRIBUTE_NORMAL, share,
			disposition, windows.FILE_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
		if err == windows.STATUS_NOT_A_DIRECTORY {
			return 0, notDirectory(current)
		}
		if err != nil {
			return 0, fmt.Errorf("couldn't prepare %s: %w", current, err)
		}
		windows.CloseHandle(h)
		h = next
		if err := checkDirectory(h, current, managed, sid); err != nil {
			return 0, err
		}
	}
	result := h
	h = 0
	return result, nil
}

func checkDirectory(h windows.Handle, path string, managed bool, user *windows.SID) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return fmt.Errorf("couldn't inspect %s: %w", path, err)
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return notDirectory(path)
	}
	if !managed {
		return nil
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("couldn't inspect permissions on %s: %w", path, err)
	}
	return checkACL(sd, path, user, true)
}

// Existing user-profile ACLs may also grant SYSTEM and local administrators
// access. Preserve them, but require private inheritance for files and folders.
func checkACL(sd *windows.SECURITY_DESCRIPTOR, path string, user *windows.SID, directory bool) error {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user) {
		return notOwned(path)
	}
	privateErr := fmt.Errorf("%s doesn't have a private user ACL", path)
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return privateErr
	}
	var inheritance byte
	for i := uint16(0); i < acl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, uint32(i), &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return privateErr
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) &&
			!(sid.IsWellKnown(windows.WinCreatorOwnerSid) && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0) {
			return privateErr
		}
		if ace.Header.AceFlags&windows.NO_PROPAGATE_INHERIT_ACE == 0 {
			inheritance |= ace.Header.AceFlags
		}
	}
	const children = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	if directory && inheritance&children != children {
		return privateErr
	}
	return nil
}

// PrivateSecurityDescriptor supplies an owner and protected, inheritable DACL
// for objects created in the user's attachment store.
func PrivateSecurityDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	_, sd, err := privateSecurity()
	return sd, err
}

// CheckPrivate verifies the owner, DACL, object kind and identity on the open
// handle. A managed file must have only one link.
func CheckPrivate(f *os.File, directory bool) error {
	defer runtime.KeepAlive(f)
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		(info.FileIndexLow == 0 && info.FileIndexHigh == 0) ||
		(!directory && info.NumberOfLinks != 1) {
		return os.ErrInvalid
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return checkACL(sd, f.Name(), user.User.Sid, directory)
}
