package setup

import (
	"errors"
	"path"
	"strings"
)

// hookCommand is the argv encoded into a provider's command handler.
// The caller also verifies the handler's provider, home, event and role.
type hookCommand struct {
	Binary, Role, Provider, Home, Event string
}

func (h hookCommand) renderPOSIX() (string, error) {
	if !path.IsAbs(h.Binary) || !path.IsAbs(h.Home) || strings.ContainsRune(h.Binary+h.Home, 0) {
		return "", errors.New("hook paths must be absolute and contain no NUL")
	}
	switch h.Provider {
	case "claude", "codex":
		if h.Event != "" || !(h.Role == "hook" || h.Provider == "claude" && h.Role == "watch") {
			return "", errors.New("invalid hook role or event")
		}
	case "agy":
		if h.Role != "hook" {
			return "", errors.New("invalid agy hook role")
		}
		switch h.Event {
		case "SessionStart", "PreInvocation", "PreToolUse", "Stop":
		default:
			return "", errors.New("invalid agy hook event")
		}
	default:
		return "", errors.New("unknown hook provider")
	}
	command := quotePOSIX(h.Binary) + " " + h.Role + " --provider " + h.Provider +
		" --managed-by cross-ping --agent-home " + quotePOSIX(h.Home)
	if h.Event != "" {
		command += " --event " + h.Event
	}
	return command, nil
}

func quotePOSIX(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// readPOSIXPath consumes precisely the single-quoted segments emitted by quotePOSIX.
func readPOSIXPath(input string) (word, rest string, ok bool) {
	if !strings.HasPrefix(input, "'") {
		return "", "", false
	}
	var out strings.Builder
	input = input[1:]
	for {
		part, tail, found := strings.Cut(input, "'")
		if !found {
			return "", "", false
		}
		out.WriteString(part)
		if !strings.HasPrefix(tail, `\''`) {
			return out.String(), tail, true
		}
		out.WriteByte('\'')
		input = tail[3:]
	}
}

func parsePOSIXHook(command string) (hookCommand, bool) {
	binary, tail, ok := readPOSIXPath(command)
	if !ok {
		return hookCommand{}, false
	}
	prefix, arg, ok := strings.Cut(tail, " --managed-by cross-ping --agent-home ")
	if !ok {
		return hookCommand{}, false
	}
	role, provider, ok := strings.Cut(strings.TrimPrefix(prefix, " "), " --provider ")
	home, suffix, quoted := readPOSIXPath(arg)
	if !ok || !quoted {
		return hookCommand{}, false
	}
	h := hookCommand{Binary: binary, Role: role, Provider: provider, Home: home, Event: strings.TrimPrefix(suffix, " --event ")}
	canonical, err := h.renderPOSIX()
	if err != nil || canonical != command {
		return hookCommand{}, false
	}
	return h, true
}
