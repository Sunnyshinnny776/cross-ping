package attach

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Only ordinary drive paths and ordinary relative paths have an attachment
// meaning. Validate components before cleaning dots, including DOS devices
// and alternate streams in a component that would otherwise disappear.
func allowedSourcePath(path string) bool {
	path = filepath.FromSlash(path)
	vol := filepath.VolumeName(path)
	if vol != "" {
		if len(vol) != 2 || vol[1] != ':' || !((vol[0] >= 'A' && vol[0] <= 'Z') || (vol[0] >= 'a' && vol[0] <= 'z')) ||
			len(path) == len(vol) || path[len(vol)] != '\\' {
			return false
		}
		path = path[len(vol)+1:]
	} else if strings.HasPrefix(path, `\`) {
		return false
	}
	for _, part := range strings.Split(path, `\`) {
		if part != "" && part != "." && part != ".." && (!validName(part) || !filepath.IsLocal(part)) {
			return false
		}
	}
	return true
}

// The opened parent determines how its child is resolved. Refuse reparse
// points (including junctions) before entering them and open the source
// without sharing writes or deletes for the duration of the snapshot.
func openSource(path string) (*os.File, error) {
	path = filepath.Clean(path)
	root := filepath.VolumeName(path) + `\`
	p, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, err
	}
	drive := windows.GetDriveType(p)
	if drive != windows.DRIVE_FIXED && drive != windows.DRIVE_REMOVABLE {
		return nil, errors.New("Choose a file on a local NTFS drive.")
	}
	const walk = windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
	h, err := windows.CreateFile(p, walk, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	parent := os.NewFile(uintptr(h), root)
	parts := strings.Split(path[len(root):], `\`)
	for i, part := range parts {
		var info windows.ByHandleFileInformation
		err = windows.GetFileInformationByHandle(windows.Handle(parent.Fd()), &info)
		if err != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
			parent.Close()
			return nil, errors.New("Could not verify an attachment directory.")
		}
		access, sharing, options := uint32(walk), uint32(share), uint32(windows.FILE_DIRECTORY_FILE)
		if i == len(parts)-1 {
			access, sharing, options = windows.GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_NON_DIRECTORY_FILE
		}
		next, err := openAt(parent, part, access, sharing, windows.FILE_OPEN, options, nil)
		parent.Close()
		if err != nil {
			return nil, err
		}
		parent = next
	}
	return parent, nil
}

func pathInfo(path string) (os.FileInfo, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	// File.Stat reads file identity from this handle. os.Stat can defer that
	// lookup to os.SameFile, which cannot report an access error to its caller.
	return f.Stat()
}

func handlePath(f *os.File) (string, error) {
	defer runtime.KeepAlive(f)
	// Asking for the volume GUID avoids aliases such as substituted drive roots
	// hiding ancestors from the protected-home and cwd comparisons.
	const volumeNameGUID = 1
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), volumeNameGUID)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buf)) {
			name := windows.UTF16ToString(buf[:n])
			if !strings.HasPrefix(name, `\\?\Volume{`) || strings.Contains(name, ":") {
				return "", errors.New("Could not verify the opened attachment path.")
			}
			return name, nil
		}
		if n > 32768 {
			return "", errors.New("Attachment path is too long.")
		}
		buf = make([]uint16, n+1)
	}
}

type sourceStamp struct {
	Size              int64
	modified, changed int64
}

// FILE_BASIC_INFO and FILE_STANDARD_INFO as returned by
// GetFileInformationByHandleEx. Timestamps are in native 100-ns ticks.
type fileBasicInfo struct {
	creation, access, write, change int64
	attributes, padding             uint32
}
type fileStandardInfo struct {
	allocation, size         int64
	links                    uint32
	deletePending, directory byte
	padding                  [2]byte
}

func sourceStat(f *os.File, budget int64) (sourceStamp, error) {
	defer runtime.KeepAlive(f)
	h := windows.Handle(f.Fd())
	typ, err := windows.GetFileType(h)
	if err != nil {
		return sourceStamp{}, err
	}
	if typ != windows.FILE_TYPE_DISK {
		return sourceStamp{}, errors.New("Choose a regular disk file as the attachment.")
	}
	var fs [32]uint16
	if err = windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil {
		return sourceStamp{}, err
	}
	if windows.UTF16ToString(fs[:]) != "NTFS" {
		return sourceStamp{}, errors.New("Choose a file on an NTFS volume.")
	}
	var b fileBasicInfo
	if err = windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b))); err != nil {
		return sourceStamp{}, err
	}
	var s fileStandardInfo
	if err = windows.GetFileInformationByHandleEx(h, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&s)), uint32(unsafe.Sizeof(s))); err != nil {
		return sourceStamp{}, err
	}
	if s.directory != 0 || b.attributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		return sourceStamp{}, errors.New("Choose a regular file without reparse points.")
	}
	if s.links != 1 || s.deletePending != 0 {
		return sourceStamp{}, errors.New("Attachment must have one live file name.")
	}
	if s.size < 0 || s.size > budget {
		return sourceStamp{}, errors.New("Attachments must total at most 32 MiB.")
	}
	return sourceStamp{s.size, b.write, b.change}, nil
}
