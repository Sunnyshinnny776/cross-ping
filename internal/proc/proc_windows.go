//go:build windows

package proc

import (
	"debug/pe"
	"errors"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openProcess(pid int, access uint32) (windows.Handle, error) {
	if pid <= 1 || uint64(pid) > 1<<32-1 {
		return 0, windows.ERROR_INVALID_PARAMETER
	}
	return windows.OpenProcess(access, false, uint32(pid))
}

// Alive treats access denied as evidence that a process exists.
func Alive(pid int) bool {
	h, err := openProcess(pid, windows.SYNCHRONIZE)
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	return running(h)
}

func running(h windows.Handle) bool {
	state, err := windows.WaitForSingleObject(h, 0)
	return err == nil && state == uint32(windows.WAIT_TIMEOUT)
}

// CodexInDir looks for codex.exe, then the native binary of an official npm installation.
func CodexInDir(dir string) string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		// Cross Ping itself may be running under x64 emulation on Windows Arm.
		var process, native uint16
		if windows.IsWow64Process2(windows.CurrentProcess(), &process, &native) == nil && native == pe.IMAGE_FILE_MACHINE_ARM64 {
			arch = "arm64"
		}
	}
	return windowsCodexInDir(dir, arch)
}

func tty(pid int) string { return "" }

func creationTime(h windows.Handle) (windows.Filetime, error) {
	var created, exited, kernel, user windows.Filetime
	err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user)
	return created, err
}

func StartTime(pid int) (int64, bool) {
	h, err := openProcess(pid, windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	created, err := creationTime(h)
	if err != nil {
		return 0, false
	}
	return created.Nanoseconds() / int64(time.Millisecond), true
}

func BootTime() (int64, error) {
	return time.Now().Add(-windows.DurationSinceBoot()).UnixMilli(), nil
}

func parent(pid int) (int, bool) {
	child, err := openProcess(pid, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(child)
	born, err := creationTime(child)
	if err != nil || !running(child) {
		return 0, false
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID != uint32(pid) {
			continue
		}
		p := int(entry.ParentProcessID)
		parentHandle, err := openProcess(p, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE)
		if err != nil {
			return 0, false
		}
		defer windows.CloseHandle(parentHandle)
		parentBorn, err := creationTime(parentHandle)
		return p, err == nil && running(parentHandle) && parentBorn.Nanoseconds() <= born.Nanoseconds()
	}
	return 0, false
}

// Arguments always anchors argv[0] to the image reported by the OS. A missing
// command line still identifies a native host and never guesses a wrapper script.
func Arguments(pid int) ([]string, bool) {
	argv, _ := readArguments(pid, false)
	return argv, len(argv) > 0
}

func hostArguments(pid int) ([]string, bool) {
	argv, complete := readArguments(pid, true)
	return argv, canIdentifyImage(argv, complete)
}

// Only a full command line distinguishes an npm host from an ordinary Node process.
func canIdentifyImage(argv []string, complete bool) bool {
	return len(argv) > 0 && (complete || !strings.EqualFold(HostName(argv), "node"))
}

// executablePath returns the image path the system reports for pid.
func executablePath(pid int) (string, bool) {
	h, err := openProcess(pid, windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	return imagePath(h)
}

func imagePath(h windows.Handle) (string, bool) {
	image := make([]uint16, 32768)
	length := uint32(len(image))
	if err := windows.QueryFullProcessImageName(h, 0, &image[0], &length); err != nil || length == 0 {
		return "", false
	}
	return windows.UTF16ToString(image[:length]), true
}

func readArguments(pid int, requireLive bool) (argv []string, complete bool) {
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if requireLive {
		access |= windows.SYNCHRONIZE
	}
	h, err := openProcess(pid, access)
	if err != nil {
		return nil, false
	}
	defer windows.CloseHandle(h)
	if requireLive && !running(h) {
		return nil, false
	}
	name, ok := imagePath(h)
	if !ok {
		return nil, false
	}
	var size uint32
	windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, nil, 0, &size)
	header := uint32(unsafe.Sizeof(windows.NTUnicodeString{}))
	// Length in UNICODE_STRING is a 16-bit byte count. Allow its terminator.
	if size >= header && size <= header+65536 {
		buf := make([]byte, size)
		var written uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &written)
		if err == nil && written >= header && written <= size {
			u := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
			start := uintptr(unsafe.Pointer(&buf[0]))
			offset := uintptr(unsafe.Pointer(u.Buffer)) - start
			if offset >= uintptr(header) && offset <= uintptr(written) && offset%2 == 0 && u.Length > 0 && u.Length%2 == 0 && uintptr(u.Length) <= uintptr(written)-offset {
				line := windows.UTF16ToString(unsafe.Slice(u.Buffer, int(u.Length)/2))
				if argv, err := windows.DecomposeCommandLine(line); err == nil && len(argv) > 0 {
					argv[0] = name
					return argv, true
				}
			}
		}
	}
	return []string{name}, false
}
