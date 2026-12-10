package testenv

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// sleeperNames are the names under which Host and Sleeper start the test binary.
var sleeperNames = map[string]bool{"claude": true, "codex": true, "agy": true, "sleep": true}

// A test binary started through a Host or Sleeper link sleeps for its first argument in seconds
// (600 by default) and exits, before any test runs. A test binary keeps its own name, which is
// never one of these.
func init() {
	name := os.Args[0]
	if runtime.GOOS == "windows" { // a hard link: the image path itself carries the name
		exe, err := os.Executable()
		if err != nil {
			return
		}
		name = exe
	}
	if !sleeperNames[strings.TrimSuffix(strings.ToLower(filepath.Base(name)), ".exe")] {
		return
	}
	seconds := 600
	if len(os.Args) > 1 {
		if n, err := strconv.Atoi(os.Args[1]); err == nil && n >= 0 {
			seconds = n
		}
	}
	time.Sleep(time.Duration(seconds) * time.Second)
	os.Exit(0)
}
