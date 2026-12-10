//go:build crossping_test

package proc

import (
	"os"
	"regexp"
	"strconv"
)

var overridePattern = regexp.MustCompile(`^(claude|codex|agy):([0-9]+)$`)

// hostOverride honors CROSS_PING_AGENT=<provider>:<pid>; this file is compiled only with the
// crossping_test tag, so release builds ignore the variable.
func hostOverride() (string, int, bool) {
	match := overridePattern.FindStringSubmatch(os.Getenv("CROSS_PING_AGENT"))
	if match == nil {
		return "", 0, false
	}
	pid, err := strconv.Atoi(match[2])
	if err != nil {
		return "", 0, false
	}
	return match[1], pid, true
}
