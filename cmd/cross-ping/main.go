package main

import (
	"context"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/Sunnyshinnny776/cross-ping/internal/cli"
)

// Release archives set version at link time.
var version string

// Go stamps untagged commits with a timestamp and revision, even in local builds.
var pseudoVersion = regexp.MustCompile(`[-.][0-9]{14}-[[:alnum:]]+(\+.*)?$`)

func commandVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		v := info.Main.Version
		if strings.HasPrefix(v, "v") && !strings.HasSuffix(v, "+dirty") && !pseudoVersion.MatchString(v) {
			return strings.TrimPrefix(v, "v")
		}
	}
	return "0.0.0-dev"
}

func main() {
	// A watcher treats a disconnected stderr as a failed delivery. Let the
	// write return EPIPE so the inbox claim is aborted and the hook exits 0.
	if len(os.Args) > 1 && strings.EqualFold(os.Args[1], "watch") {
		signal.Ignore(syscall.SIGPIPE)
	}
	os.Exit(cli.Run(context.Background(), commandVersion(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
