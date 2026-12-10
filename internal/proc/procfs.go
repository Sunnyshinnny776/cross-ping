package proc

import (
	"bytes"
	"strconv"
	"strings"
)

// Parsing of Linux /proc files. It is kept free of build constraints so that it is tested on every
// platform; proc_linux.go reads the files.

// userHZ is the clock-tick rate of /proc/<pid>/stat times on Linux.
const userHZ = 100

// procStat holds the fields of /proc/<pid>/stat that probing uses.
type procStat struct {
	parent     int   // field 4
	ttyNr      int64 // field 7
	startTicks int64 // field 22, clock ticks after boot
}

// parseStat parses /proc/<pid>/stat after the last ")", since the command name in field 2 may
// itself contain spaces and parentheses.
func parseStat(data string) (procStat, bool) {
	end := strings.LastIndexByte(data, ')')
	if end < 0 {
		return procStat{}, false
	}
	fields := strings.Fields(data[end+1:]) // fields[0] is field 3, so field n is fields[n-3]
	if len(fields) < 20 {
		return procStat{}, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil || parent < 0 {
		return procStat{}, false
	}
	ttyNr, err := strconv.ParseInt(fields[4], 10, 64)
	if err != nil {
		return procStat{}, false
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || start < 0 {
		return procStat{}, false
	}
	return procStat{parent: parent, ttyNr: ttyNr, startTicks: start}, true
}

// parseBootTime returns the "btime" of /proc/stat, in seconds since the epoch.
func parseBootTime(data string) (int64, bool) {
	for _, line := range strings.Split(data, "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return seconds, err == nil && seconds > 0
		}
	}
	return 0, false
}

// splitCmdline splits /proc/<pid>/cmdline on NUL, keeping spaces inside arguments. An empty command
// line (a kernel thread or a zombie) is "unknown".
func splitCmdline(data []byte) ([]string, bool) {
	data = bytes.TrimSuffix(data, []byte{0})
	if len(data) == 0 {
		return nil, false
	}
	return strings.Split(string(data), "\x00"), true
}

// ttyName names the terminal of tty_nr: pts/<n> for majors 136–143, tty<n> for major 4, otherwise
// none.
func ttyName(ttyNr int64) string {
	major := (ttyNr >> 8) & 0xfff
	minor := (ttyNr & 0xff) | ((ttyNr >> 12) & 0xfff00)
	switch {
	case ttyNr == 0:
		return ""
	case major >= 136 && major <= 143:
		return "pts/" + strconv.FormatInt((major-136)*256+minor, 10)
	case major == 4:
		return "tty" + strconv.FormatInt(minor, 10)
	}
	return ""
}
