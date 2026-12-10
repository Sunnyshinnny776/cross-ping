package proc

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

func kinfo(pid int) (*unix.KinfoProc, bool) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info == nil || int(info.Proc.P_pid) != pid {
		return nil, false
	}
	return info, true
}

func parent(pid int) (int, bool) {
	info, ok := kinfo(pid)
	if !ok {
		return 0, false
	}
	return int(info.Eproc.Ppid), true
}

// Arguments returns the argument vector of pid with its element boundaries (KERN_PROCARGS2),
// falling back to `ps -o command=` split on whitespace; ok is false when neither works.
func Arguments(pid int) (argv []string, ok bool) {
	if pid <= 0 {
		return nil, false
	}
	if argv := procArgs(pid); len(argv) > 0 {
		return argv, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "command=", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		return nil, false
	}
	fields := strings.Fields(string(out))
	return fields, len(fields) > 0
}

// procArgs parses KERN_PROCARGS2: argc, the executable path, NUL padding, then argc arguments.
func procArgs(pid int) []string {
	buffer, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(buffer) < 4 {
		return nil
	}
	argc := int(binary.LittleEndian.Uint32(buffer[:4]))
	rest := buffer[4:]
	end := bytes.IndexByte(rest, 0) // executable path
	if end < 0 {
		return nil
	}
	rest = rest[end:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	var argv []string
	for len(argv) < argc && len(rest) > 0 {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			end = len(rest)
		}
		argv = append(argv, string(rest[:end]))
		if end == len(rest) {
			break
		}
		rest = rest[end+1:]
	}
	return argv
}

// executablePath returns the executable path the kernel keeps for pid, as proc_pidpath(3) does.
func executablePath(pid int) (string, bool) {
	const (
		procInfoCallPIDInfo    = 2
		procPIDPathInfo        = 11
		procPIDPathInfoMaxSize = 4 * 1024
	)
	if pid <= 0 {
		return "", false
	}
	buffer := make([]byte, procPIDPathInfoMaxSize)
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid), procPIDPathInfo, 0,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if errno != 0 {
		return "", false
	}
	path, _, _ := bytes.Cut(buffer, []byte{0})
	return string(path), len(path) > 0
}

func tty(pid int) string {
	info, ok := kinfo(pid)
	if !ok || info.Eproc.Tdev == -1 {
		return ""
	}
	return deviceName(uint64(uint32(info.Eproc.Tdev)))
}

// deviceName finds the /dev entry of a character device: pseudo-terminals are /dev/ttysNNN, any
// other terminal is looked up in /dev. The result always starts with "tty".
func deviceName(device uint64) string {
	guess := fmt.Sprintf("ttys%03d", unix.Minor(device))
	if rdev(guess) == device {
		return guess
	}
	entries, err := os.ReadDir("/dev")
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "tty") && rdev(entry.Name()) == device {
			return entry.Name()
		}
	}
	return ""
}

func rdev(name string) uint64 {
	var stat unix.Stat_t
	if unix.Stat("/dev/"+name, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		return ^uint64(0)
	}
	return uint64(uint32(stat.Rdev))
}

// StartTime returns the start time of pid in milliseconds since the epoch.
func StartTime(pid int) (ms int64, ok bool) {
	info, found := kinfo(pid)
	if !found {
		return 0, false
	}
	start := info.Proc.P_starttime
	return int64(start.Sec)*1000 + int64(start.Usec)/1000, true
}

// BootTime returns the system boot time in milliseconds since the epoch.
func BootTime() (int64, error) {
	boot, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, fmt.Errorf("couldn't read the boot time: %w", err)
	}
	return int64(boot.Sec)*1000 + int64(boot.Usec)/1000, nil
}
