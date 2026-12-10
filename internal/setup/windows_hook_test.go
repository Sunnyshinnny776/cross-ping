package setup

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestCodexWindowsHookOwnership(t *testing.T) {
	h := hookCommand{Binary: `C:\Program Files\cross-ping.exe`, Provider: "codex", Role: "hook", Home: `C:\Users\名字 O'Brien & 100%!\Codex`}
	cmd, err := h.renderWindows()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cmd, `& "C:\Program Files\cross-ping.exe" hook --provider codex --managed-by cross-ping --agent-home "`) || strings.ContainsAny(cmd, "%!") {
		t.Fatal(cmd)
	}
	for _, p := range []string{h.Home, "C:\\`$x $(example) “quotes”", `\\host\share\Codex`, `D:\`, `C:\literal$([char]37)`} {
		h.Home = p
		rendered, err := h.renderWindows()
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := parseWindowsHook(rendered); !ok || got != h {
			t.Fatalf("%q -> %#v", rendered, got)
		}
		for _, modified := range []string{rendered + " extra", strings.TrimPrefix(rendered, "& "), strings.Replace(rendered, "--managed-by", "--other", 1)} {
			if _, ok := parseWindowsHook(modified); ok {
				t.Fatal(modified)
			}
		}
	}
	for _, bad := range []string{`C:relative`, `\rooted`, `relative`, "C:\\bad\npath", `C:\a"b`} {
		h.Home = bad
		if _, err := h.renderWindows(); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestWindowsHostInvocationFormats(t *testing.T) {
	const binary = `C:\Program Files\test & tools\cross-ping.exe`
	for _, h := range []hookCommand{
		{Binary: binary, Role: "hook", Provider: "claude", Home: `C:\QA %PATH%! & 中文\.claude`},
		{Binary: binary, Role: "watch", Provider: "claude", Home: `\\server\user home\.claude`},
		{Binary: binary, Role: "hook", Provider: "codex", Home: `C:\QA %PATH%! & 中文\.codex`},
		{Binary: binary, Role: "hook", Provider: "agy", Home: `C:\Test & 中文\.gemini`, Event: "SessionStart"},
	} {
		i, err := h.invocation(true)
		if err != nil {
			t.Fatal(err)
		}
		if h.Provider == "claude" && (i.Command != binary || len(i.Args) != 7 || i.Args[0] != h.Role || i.Args[6] != h.Home) {
			t.Fatalf("not a native exec-form invocation: %+v", i)
		}
		if h.Provider != "claude" && i.Args != nil {
			t.Fatal("unexpected args", i)
		}
		if parsed, ok := i.parse(h.Provider, true); !ok || parsed != h {
			t.Fatalf("parse: %+v %v; want %+v", parsed, ok, h)
		}
		i.Args = append(i.Args, "--user-change")
		if _, ok := i.parse(h.Provider, true); ok {
			t.Fatal("recognized edited invocation")
		}
	}
}

func TestWindowsClaudeNpmExecutable(t *testing.T) {
	e := testenv.New(t)
	root := filepath.Join(e.Root, "npm prefix")
	modules := filepath.Join(root, "node_modules")
	path := filepath.Join(modules, "@anthropic-ai", "claude-code", "bin", "claude.exe")
	writeFixture(t, path, "postinstall placeholder")
	writeFixture(t, filepath.Join(root, "claude.cmd"), "unused npm shim")
	if got := windowsClaudeInDir(root); got != "" {
		t.Fatalf("accepted placeholder %q", got)
	}
	// The lookup checks the native executable prefix; this inert fixture is never run.
	writeFixture(t, path, "MZ")
	for _, dir := range []string{root, filepath.Join(modules, ".bin")} {
		if got := windowsClaudeInDir(dir); got != path {
			t.Fatalf("lookup from %q = %q; want %q", dir, got, path)
		}
	}
}
