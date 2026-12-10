package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// systemGit is the macOS stand-in that runs the git of the selected developer tools and, when none
// are installed, asks the user to install them instead. xcode-select -p only reports the selection.
var (
	systemGit   = "/usr/bin/git"
	xcodeSelect = "/usr/bin/xcode-select"
)

// gitUsable reports whether exe can run git without prompting: anything but the system stand-in, or
// the stand-in when the selected developer directory holds a git.
func gitUsable(exe string) bool {
	if real, err := filepath.EvalSymlinks(exe); err != nil || real != systemGit {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, xcodeSelect, "-p").Output()
	if err != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(strings.TrimSpace(string(out)), "usr", "bin", "git"))
	return err == nil && !info.IsDir()
}
