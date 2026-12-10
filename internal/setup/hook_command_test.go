package setup

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestPOSIXHookCommand(t *testing.T) {
	testenv.New(t)
	for _, h := range []hookCommand{
		{"/old/location/cross-ping", "hook", "claude", "/account", ""},
		{"/Bob's App/cross-ping", "watch", "claude", "/one '' two/", ""},
		{"/space bin/cross-ping", "hook", "codex", "/config/$HOME; *", ""},
		{"/app", "hook", "agy", "/my home", "PreToolUse"},
		{"/'", "hook", "agy", "/'", "PreInvocation"},
		{"/a", "hook", "agy", "/b", "SessionStart"},
		{"/a", "hook", "agy", "/b", "Stop"},
	} {
		t.Run(h.Provider+h.Role+h.Event, func(t *testing.T) {
			cmd, err := h.renderPOSIX()
			if err != nil {
				t.Fatal(err)
			}
			got, ok := parsePOSIXHook(cmd)
			if !ok || got != h {
				t.Fatalf("%q parsed as %#v (%t)", cmd, got, ok)
			}
		})
	}
	h := hookCommand{"/it's a bin", "hook", "codex", "/a b", ""}
	cmd, err := h.renderPOSIX()
	if err != nil || cmd != `'/it'\''s a bin' hook --provider codex --managed-by cross-ping --agent-home '/a b'` {
		t.Fatalf("render = %q, %v", cmd, err)
	}
	for _, bad := range []string{
		cmd + " ", cmd + " --extra", cmd + " && other", "echo " + cmd, "VAR=x " + cmd,
		cmd + " --event Stop", strings.Replace(cmd, "'/a b'", "relative", 1),
		strings.Replace(cmd, "'/a b'", "'relative'", 1), strings.Replace(cmd, "codex", "Codex", 1),
		strings.Replace(cmd, " hook ", " watch ", 1), strings.Replace(cmd, "codex", "agy", 1),
		strings.Replace(cmd, "codex", "agy", 1) + " --event PostToolUse", cmd[:len(cmd)-1],
		strings.Replace(cmd, " --provider ", "  --provider ", 1), cmd + "\x00",
	} {
		if _, ok := parsePOSIXHook(bad); ok {
			t.Errorf("recognized modified command %q", bad)
		}
	}
}

func TestPOSIXShellReadsRenderedPaths(t *testing.T) {
	env := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell integration")
	}
	for _, name := range []string{"two words", "O'Brien", "literal;$HOME"} {
		h := hookCommand{Binary: filepath.Join(env.Root, name, "cross-ping"), Role: "hook", Provider: "agy", Home: filepath.Join(env.Home, name), Event: "Stop"}
		command, err := h.renderPOSIX()
		if err != nil {
			t.Fatal(err)
		}
		// Let sh parse the arguments but don't launch the hypothetical hook.
		out, err := exec.Command("/bin/sh", "-c", "set -- "+command+`; printf '%s\000' "$@"`).Output()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{h.Binary, "hook", "--provider", "agy", "--managed-by", "cross-ping", "--agent-home", h.Home, "--event", "Stop"}
		if string(out) != strings.Join(want, "\x00")+"\x00" {
			t.Errorf("shell parsed %q as %q", command, out)
		}
	}
}
