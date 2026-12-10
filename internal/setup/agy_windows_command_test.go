package setup

import (
	"strings"
	"testing"
)

func TestAgyWindowsCommand(t *testing.T) {
	h := hookCommand{Binary: `C:\Program Files\研究 & QA\cross-ping.exe`, Provider: "agy", Role: "hook", Home: `C:\Users\张三 & QA\.gemini`, Event: "SessionStart"}
	const want = `"C:\Program Files\研究 & QA\cross-ping.exe" hook --provider agy --managed-by cross-ping --agent-home "C:\Users\张三 & QA\.gemini" --event SessionStart`
	cmd, err := h.renderWindowsAgy()
	if err != nil || cmd != want {
		t.Fatalf("rendered %q, %v; want %q", cmd, err, want)
	}
	for _, event := range []string{"SessionStart", "Stop", "PreToolUse", "PreInvocation"} {
		h.Event = event
		for _, home := range []string{`D:\`, `C:\Users\O'Brien (研发) & QA`, `\\server\团队 目录\`} {
			h.Home = home
			cmd, err := h.renderWindowsAgy()
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := parseWindowsAgyHook(cmd); !ok || got != h {
				t.Fatalf("parse(%q) = %+v, %t; want %+v", cmd, got, ok, h)
			}
		}
	}
	for _, modified := range []string{want + " extra", "& " + want, "cmd /c " + want,
		strings.Replace(want, "--managed-by cross-ping", "--managed-by other", 1),
		strings.Replace(want, " --provider", "  --provider", 1), strings.Replace(want, "SessionStart", "Unknown", 1),
		strings.Replace(want, `.gemini"`, `.gemini\"`, 1), strings.Replace(want, "张三", "%TEMP%", 1),
		strings.Replace(want, "张三", "!name!", 1), strings.Replace(want, "张三", `a"b`, 1)} {
		if _, ok := parseWindowsAgyHook(modified); ok {
			t.Errorf("claimed a modified command: %q", modified)
		}
	}
}

func TestAgyWindowsUnrepresentableCommand(t *testing.T) {
	base := hookCommand{Binary: `C:\Tools\cross-ping.exe`, Provider: "agy", Role: "hook", Home: `C:\Users\QA`, Event: "Stop"}
	reject := func(h hookCommand) {
		t.Helper()
		if cmd, err := h.renderWindowsAgy(); err == nil || cmd != "" {
			t.Fatalf("expected rejection, got %q, %v", cmd, err)
		}
	}
	for _, path := range []string{`C:relative`, `\single`, `C:\a"b`, "C:\\x\r\n", "C:\\bad\xff", `C:\` + strings.Repeat("😀", 4100)} {
		h := base
		h.Home = path
		reject(h)
		h = base
		h.Binary = path + ".exe"
		reject(h)
	}
	for _, field := range []string{"binary", "provider", "role", "event"} {
		h := base
		switch field {
		case "binary":
			h.Binary = `C:\Tools\cross-ping.cmd`
		case "provider":
			h.Provider = "codex"
		case "role":
			h.Role = "watch"
		case "event":
			h.Event = "Stop extra"
		}
		reject(h)
	}
}

func TestAgyWindowsExpansionCharacters(t *testing.T) {
	base := hookCommand{Binary: `C:\Tools\cross-ping.exe`, Provider: "agy", Role: "hook", Home: `D:\`, Event: "PreToolUse"}
	for _, h := range []hookCommand{
		{Binary: `C:\程序 %PATH% !XP_NAME! & QA\cross-ping.exe`, Home: base.Home, Provider: "agy", Role: "hook", Event: "Stop"},
		{Binary: base.Binary, Home: `C:\研究 O'Brien 100% & !完成!\`, Provider: "agy", Role: "hook", Event: "SessionStart"},
	} {
		cmd, err := h.renderWindowsAgy()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(cmd, agyProcessStart) || strings.ContainsAny(strings.TrimPrefix(cmd, agyProcessStart), "%!") {
			t.Fatal("variable path text exposed to cmd")
		}
		got, ok := parseWindowsAgyHook(cmd)
		if !ok || got != h {
			t.Fatalf("lost path identity: %+v, %v", got, ok)
		}
		for _, changed := range []string{
			cmd + " extra", strings.Replace(cmd, "UseShellExecute=$false", "UseShellExecute=$true", 1),
			strings.Replace(cmd, agyProcessHome, "x"+agyProcessHome, 1), strings.Replace(cmd, agyProcessEnd, ";exit 0", 1),
			strings.Replace(cmd, agyProcessStart, agyProcessStart+" ", 1),
		} {
			if _, ok := parseWindowsAgyHook(changed); ok {
				t.Fatal("claimed an edited special-path handler")
			}
		}
	}
}
