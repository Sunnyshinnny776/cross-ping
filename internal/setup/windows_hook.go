package setup

import (
	"errors"
	"strings"
	"unicode"
)

// Native Codex uses its local environment's PowerShell. The call operator
// invokes a quoted executable, and each path remains a single argument.
// Keep cmd expansion characters out of the generated text as well: Codex
// has a separate COMSPEC fallback when no environment shell is available.
var psEscape = strings.NewReplacer(
	"`", "``", "$", "`$", "%", "$([char]37)", "!", "$([char]33)",
	"“", "$([char]8220)", "”", "$([char]8221)", "„", "$([char]8222)",
)

func quoteWindowsPath(p string) string { return `"` + psEscape.Replace(p) + `"` }

func absoluteWindowsPath(p string) bool {
	if strings.ContainsRune(p, '"') || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	if strings.HasPrefix(p, `\\`) {
		server, tail, ok := strings.Cut(p[2:], `\`)
		return ok && server != "" && tail != "" && tail[0] != '\\'
	}
	return len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && p[2] == '\\'
}

func (h hookCommand) renderWindows() (string, error) {
	if h.Provider != "codex" || h.Role != "hook" || h.Event != "" || !absoluteWindowsPath(h.Home) || !absoluteWindowsPath(h.Binary) || !strings.HasSuffix(strings.ToLower(h.Binary), ".exe") {
		return "", errors.New("Windows hooks require native Codex and absolute Windows executable and home paths")
	}
	return "& " + quoteWindowsPath(h.Binary) + " hook --provider codex --managed-by cross-ping --agent-home " + quoteWindowsPath(h.Home), nil
}

var psUnescape = strings.NewReplacer(
	"``", "`", "`$", "$", "$([char]37)", "%", "$([char]33)", "!",
	"$([char]8220)", "“", "$([char]8221)", "”", "$([char]8222)", "„",
)

func readWindowsPath(text string) (path, tail string, ok bool) {
	if !strings.HasPrefix(text, `"`) {
		return "", "", false
	}
	word, tail, ok := strings.Cut(text[1:], `"`)
	if !ok {
		return "", "", false
	}
	return psUnescape.Replace(word), tail, true
}

func parseWindowsHook(cmd string) (hookCommand, bool) {
	raw, ok := strings.CutPrefix(cmd, "& ")
	if !ok {
		return hookCommand{}, false
	}
	binary, tail, ok := readWindowsPath(raw)
	if !ok {
		return hookCommand{}, false
	}
	raw, ok = strings.CutPrefix(tail, " hook --provider codex --managed-by cross-ping --agent-home ")
	if !ok {
		return hookCommand{}, false
	}
	home, tail, ok := readWindowsPath(raw)
	if !ok || tail != "" {
		return hookCommand{}, false
	}
	h := hookCommand{Binary: binary, Home: home, Role: "hook", Provider: "codex"}
	want, err := h.renderWindows()
	return h, err == nil && want == cmd
}

// Claude command hooks with args use CreateProcess directly, bypassing shell parsing.
func (h hookCommand) windowsClaudeArgs() ([]string, error) {
	if h.Provider != "claude" || h.Event != "" || (h.Role != "hook" && h.Role != "watch") ||
		!absoluteWindowsPath(h.Binary) || !absoluteWindowsPath(h.Home) || !strings.HasSuffix(strings.ToLower(h.Binary), ".exe") {
		return nil, errors.New("Claude hooks require a native Windows executable and an absolute agent home")
	}
	return []string{h.Role, "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", h.Home}, nil
}
