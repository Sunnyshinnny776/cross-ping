package proc

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// Process probing on Linux reads /proc.

func readStat(pid int) (procStat, bool) {
	if pid <= 0 {
		return procStat{}, false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	return parseStat(string(data))
}

func parent(pid int) (int, bool) {
	stat, ok := readStat(pid)
	return stat.parent, ok
}

// Arguments returns the argument vector of pid from /proc/<pid>/cmdline, split on NUL.
func Arguments(pid int) (argv []string, ok bool) {
	if pid <= 0 {
		return nil, false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, false
	}
	return splitCmdline(data)
}

func tty(pid int) string {
	stat, ok := readStat(pid)
	if !ok {
		return ""
	}
	return ttyName(stat.ttyNr)
}

// StartTime returns the start time of pid in milliseconds since the epoch: the boot time plus field
// 22 of /proc/<pid>/stat in clock ticks.
func StartTime(pid int) (ms int64, ok bool) {
	stat, found := readStat(pid)
	if !found {
		return 0, false
	}
	boot, err := BootTime()
	if err != nil {
		return 0, false
	}
	return boot + stat.startTicks*1000/userHZ, true
}

// BootTime returns the system boot time in milliseconds since the epoch, from "btime" of
// /proc/stat.
func BootTime() (int64, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, fmt.Errorf("couldn't read the boot time: %w", err)
	}
	seconds, ok := parseBootTime(string(data))
	if !ok {
		return 0, errors.New("couldn't read the boot time: no btime in /proc/stat")
	}
	return seconds * 1000, nil
}
