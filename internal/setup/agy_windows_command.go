package setup

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const agyWindowsHookArgs = " hook --provider agy --managed-by cross-ping --agent-home "

// For paths cmd would expand, use the inbox Windows PowerShell executable.
// Only path data is encoded. Process.Start executes the binary directly with
// inherited standard handles, outside PowerShell's text pipeline.
const (
	agyProcessStart = `"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command "$ErrorActionPreference='Stop';$p=New-Object System.Diagnostics.ProcessStartInfo;$p.UseShellExecute=$false;$u=[Text.Encoding]::UTF8;$p.FileName=$u.GetString([Convert]::FromBase64String('`
	agyProcessHome  = `'));$p.Arguments='hook --provider agy --managed-by cross-ping --agent-home '+$u.GetString([Convert]::FromBase64String('`
	agyProcessEvent = `'))+' --event `
	agyProcessEnd   = `';$child=[Diagnostics.Process]::Start($p);$child.WaitForExit();exit $child.ExitCode"`
)

// agy 1.5.25 supplies the outer cmd /s /c quotes. This is the inner command
// only. Double quotes protect spaces and '&', but not environment expansion.
func (h hookCommand) renderWindowsAgy() (string, error) {
	if h.Provider != "agy" || h.Role != "hook" {
		return "", errors.New("expected an agy command hook")
	}
	switch h.Event {
	case "SessionStart", "PreInvocation", "PreToolUse", "Stop":
	default:
		return "", errors.New("invalid agy hook event")
	}
	for _, p := range []string{h.Binary, h.Home} {
		if !utf8.ValidString(p) || !absoluteWindowsPath(p) {
			return "", errors.New("agy hooks require absolute Windows paths without quotes or control characters")
		}
	}
	if !strings.HasSuffix(strings.ToLower(h.Binary), ".exe") {
		return "", errors.New("agy hooks require a native Windows .exe")
	}
	// The native argv decoder consumes pairs of backslashes before a closing
	// quote. Double the trailing run to preserve even a drive-root home.
	tail := len(h.Home) - len(strings.TrimRight(h.Home, `\`))
	homeArg := `"` + h.Home + strings.Repeat(`\`, tail) + `"`
	command := `"` + h.Binary + `"` + agyWindowsHookArgs + homeArg + " --event " + h.Event
	if strings.ContainsAny(h.Binary+h.Home, "%!") {
		command = agyProcessStart + base64.StdEncoding.EncodeToString([]byte(h.Binary)) +
			agyProcessHome + base64.StdEncoding.EncodeToString([]byte(homeArg)) + agyProcessEvent + h.Event + agyProcessEnd
	}
	if len(utf16.Encode([]rune(command)))+len(`cmd /s /c ""`) > 8191 {
		return "", errors.New("agy hook command exceeds the Windows cmd length limit")
	}
	return command, nil
}

// Recognize only the exact form we emit, leaving edited handlers unowned.
func parseWindowsAgyHook(command string) (hookCommand, bool) {
	var binary, homeArg, event string
	if raw, special := strings.CutPrefix(command, agyProcessStart); special {
		exe, raw, ok := strings.Cut(raw, agyProcessHome)
		if !ok {
			return hookCommand{}, false
		}
		arg, rest, ok := strings.Cut(raw, agyProcessEvent)
		if !ok {
			return hookCommand{}, false
		}
		event, ok = strings.CutSuffix(rest, agyProcessEnd)
		if !ok {
			return hookCommand{}, false
		}
		b, err := base64.StdEncoding.DecodeString(exe)
		if err != nil {
			return hookCommand{}, false
		}
		a, err := base64.StdEncoding.DecodeString(arg)
		if err != nil {
			return hookCommand{}, false
		}
		binary, homeArg = string(b), string(a)
	} else {
		raw, ok := strings.CutPrefix(command, `"`)
		if !ok {
			return hookCommand{}, false
		}
		binary, raw, ok = strings.Cut(raw, `"`+agyWindowsHookArgs)
		if !ok {
			return hookCommand{}, false
		}
		homeArg, event, ok = strings.Cut(raw, `" --event `)
		if !ok {
			return hookCommand{}, false
		}
		homeArg += `"`
	}
	if len(homeArg) < 2 || homeArg[0] != '"' || homeArg[len(homeArg)-1] != '"' {
		return hookCommand{}, false
	}
	home := homeArg[1 : len(homeArg)-1]
	tail := len(home) - len(strings.TrimRight(home, `\`))
	h := hookCommand{Binary: binary, Provider: "agy", Role: "hook", Home: home[:len(home)-tail/2], Event: event}
	rendered, err := h.renderWindowsAgy()
	if err != nil || rendered != command {
		return hookCommand{}, false
	}
	return h, true
}
