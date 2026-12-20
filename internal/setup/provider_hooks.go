package setup

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// HookTimeout is the timeout written for a synchronous hook, except Codex hooks on Windows. The
// host counts it from when it starts the hook command, including any shell it starts it through.
const HookTimeout = 10 * time.Second

// windowsCodexHookTimeout covers Codex starting each hook through PowerShell on Windows, whose
// cold start alone can take most of 10 seconds.
const windowsCodexHookTimeout = 30 * time.Second

// WatchTimeout is the timeout written for Claude's asyncRewake watch hooks, which Claude Code
// enforces; the watcher exits five minutes before it. Earlier builds wrote one hour.
const (
	WatchTimeout       = 24 * time.Hour
	legacyWatchTimeout = time.Hour
)

func hookTimeout(provider string, windows bool) time.Duration {
	if windows && provider == "codex" {
		return windowsCodexHookTimeout
	}
	return HookTimeout
}

type hookSpec struct {
	event, role, matcher string
	enabled              bool
}

func hookSpecs(provider string, o store.Options) []hookSpec {
	if provider == "agy" {
		return []hookSpec{{"SessionStart", "hook", "", true}, {"PreInvocation", "hook", "", true}, {"PreToolUse", "hook", "*", o.EditGuard}, {"Stop", "hook", "", true}}
	}
	matcher := "apply_patch|Edit|Write"
	if provider == "claude" {
		matcher = "Edit|Write|MultiEdit|NotebookEdit"
	}
	s := []hookSpec{{"SessionStart", "hook", "", true}, {"UserPromptSubmit", "hook", "", true}, {"Stop", "hook", "", true}, {"SessionEnd", "hook", "", true}, {"PreToolUse", "hook", matcher, o.EditGuard}}
	if provider == "claude" {
		s = append(s, hookSpec{"SessionStart", "watch", "", o.Wake}, hookSpec{"Stop", "watch", "", o.Wake})
	}
	return s
}

func (s hookSpec) handler(h Home, binary string) (json.RawMessage, error) {
	if s.role == "watch" {
		return s.handlerWithTimeout(h, binary, WatchTimeout)
	}
	return s.handlerWithTimeout(h, binary, hookTimeout(h.Provider, runtime.GOOS == "windows"))
}

func (s hookSpec) handlerWithTimeout(h Home, binary string, timeout time.Duration) (json.RawMessage, error) {
	command := hookCommand{Binary: binary, Role: s.role, Provider: h.Provider, Home: h.Path}
	if h.Provider == "agy" {
		command.Event = s.event
	}
	invocation, err := command.invocation(runtime.GOOS == "windows")
	if err != nil {
		return nil, err
	}
	handler := map[string]any{"type": "command", "command": invocation.Command, "timeout": int(timeout / time.Second)}
	if invocation.Args != nil {
		handler["args"] = invocation.Args
	}
	if s.role == "watch" {
		handler["asyncRewake"] = true
	}
	return json.RawMessage(raw(handler)), nil
}

type hookEdit struct {
	home          Home
	binary, file  string
	report        io.Writer
	knownBinaries map[string]bool
	owned         bool
}

type hookInvocation struct {
	Command string
	Args    []string
}

func (h hookCommand) invocation(windows bool) (hookInvocation, error) {
	if windows && h.Provider == "claude" {
		args, err := h.windowsClaudeArgs()
		return hookInvocation{Command: h.Binary, Args: args}, err
	}
	render := h.renderPOSIX
	if windows {
		render = h.renderWindows
		if h.Provider == "agy" {
			render = h.renderWindowsAgy
		}
	}
	command, err := render()
	return hookInvocation{Command: command}, err
}

func (i hookInvocation) parse(provider string, windows bool) (hookCommand, bool) {
	if windows && provider == "claude" {
		if len(i.Args) != 7 {
			return hookCommand{}, false
		}
		h := hookCommand{Binary: i.Command, Role: i.Args[0], Provider: provider, Home: i.Args[6]}
		want, err := h.windowsClaudeArgs()
		return h, err == nil && slices.Equal(want, i.Args)
	}
	if i.Args != nil {
		return hookCommand{}, false
	}
	if windows && provider == "agy" {
		return parseWindowsAgyHook(i.Command)
	}
	if windows {
		return parseWindowsHook(i.Command)
	}
	return parsePOSIXHook(i.Command)
}

// Match the exact handler shape; never execute a command to classify it.
func (e *hookEdit) owns(entry json.RawMessage, s hookSpec, matcher string) bool {
	var obj hookInvocation
	if json.Unmarshal(entry, &obj) != nil {
		return false
	}
	h, ok := obj.parse(e.home.Provider, runtime.GOOS == "windows")
	if ok && h.Home == e.home.Path && h.Provider == e.home.Provider && h.Role == s.role && matcher == s.matcher {
		want, err := s.handler(e.home, h.Binary)
		if err == nil && !sameJSON(want, entry) {
			// Earlier builds wrote HookTimeout for every host and one hour for watches: still
			// ours, replaced on enable.
			legacy := HookTimeout
			if s.role == "watch" {
				legacy = legacyWatchTimeout
			}
			want, err = s.handlerWithTimeout(e.home, h.Binary, legacy)
		}
		if err == nil && sameJSON(want, entry) {
			e.knownBinaries[h.Binary] = true
			e.owned = true
			return true
		}
	}
	if !ok || h.Role == s.role {
		_, tail, quoted := readPOSIXPath(obj.Command)
		if runtime.GOOS == "windows" {
			_, tail, quoted = readWindowsPath(strings.TrimPrefix(obj.Command, "& "))
		}
		execPrefix := len(obj.Args) >= 5 && slices.Equal(obj.Args[:5], []string{s.role, "--provider", e.home.Provider, "--managed-by", "cross-ping"})
		agyTemplate := runtime.GOOS == "windows" && e.home.Provider == "agy" && strings.HasPrefix(obj.Command, agyProcessStart)
		if execPrefix || agyTemplate || quoted && strings.HasPrefix(tail, " "+s.role+" --provider "+e.home.Provider+" --managed-by cross-ping ") {
			fmt.Fprintf(e.report, "%s %s %s: Modified cross-ping entry found and left in place. Review it manually.\n", e.home.Provider, e.file, s.event)
		}
	}
	return false
}

func (e *hookEdit) apply(o *orderedObject, action string, specs []hookSpec) error {
	key := "hooks"
	if e.home.Provider == "agy" {
		key = "cross-ping"
	}
	existing := o.get(key) != nil
	return editChild(o, key, func(events *orderedObject) error {
		for _, s := range specs {
			items, err := readArray(events.get(s.event))
			if err != nil {
				return err
			}
			direct := e.home.Provider == "agy" && s.matcher == ""
			kept := make([]json.RawMessage, 0, len(items)+1)
			removed := false
			for _, item := range items {
				if direct {
					if e.owns(item, s, "") {
						removed = true
						continue
					}
				} else {
					group, err := readJSONObject(item)
					if err == nil && group.get("hooks") != nil {
						matcher := ""
						if m := group.get("matcher"); m != nil && (m.Kind() != '"' || json.Unmarshal(m, &matcher) != nil) {
							kept = append(kept, item)
							continue
						}
						handlers, err := readArray(group.get("hooks"))
						if err != nil {
							return err
						}
						left := slices.DeleteFunc(handlers[:len(handlers):len(handlers)], func(h json.RawMessage) bool { return e.owns(h, s, matcher) })
						if len(left) != len(handlers) {
							removed = true
							if len(left) == 0 && (len(group) == 1 || len(group) == 2 && group.get("matcher") != nil) {
								continue
							}
							setArray(&group, "hooks", left)
							item, err = group.encode(false)
							if err != nil {
								return err
							}
						}
					}
				}
				kept = append(kept, item)
			}
			if action != "disable" && s.enabled {
				h, err := s.handler(e.home, e.binary)
				if err != nil {
					return err
				}
				if !direct {
					g := map[string]any{"hooks": []json.RawMessage{h}}
					if s.matcher != "" {
						g["matcher"] = s.matcher
					}
					h = json.RawMessage(raw(g))
				}
				kept = append(kept, h)
			} else if !removed {
				continue
			}
			setArray(events, s.event, kept)
		}
		if existing && e.home.Provider == "agy" && action != "disable" && !e.owned {
			return fmt.Errorf("%s: cross-ping hook name is in use", e.file)
		}
		return nil
	})
}

func editAllows(o *orderedObject, provider, action string, allowed []string) error {
	return editChild(o, "permissions", func(perms *orderedObject) error {
		old, err := readArray(perms.get("allow"))
		if err != nil {
			return err
		}
		var next []json.RawMessage
		managed := func(tool string) string {
			if provider == "agy" {
				return "mcp(cross-ping/" + tool + ")"
			}
			return "mcp__cross-ping__" + tool
		}
		for _, item := range old {
			var rule string
			_ = json.Unmarshal(item, &rule)
			ours := strings.HasPrefix(rule, "mcp__cross-ping__")
			if provider == "agy" {
				ours = strings.HasPrefix(rule, "mcp(cross-ping/") && strings.HasSuffix(rule, ")")
			}
			if !ours || action != "disable" && rule == managed("share_files") {
				next = append(next, item)
			}
		}
		if action != "disable" {
			for _, tool := range allowed {
				next = append(next, json.RawMessage(raw(managed(tool))))
			}
		}
		if len(next) != 0 || len(old) != 0 {
			setArray(perms, "allow", next)
		}
		return nil
	})
}

// ReportInstallations checks files only. A host may still need to load or trust them.
func ReportInstallations(out io.Writer, opts store.Options) ([]string, error) {
	homes, err := registeredHomes()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var missing []string
	for _, h := range homes {
		if !validHome(h) {
			return nil, fmt.Errorf("invalid registered home")
		}
		hooks := hookStatus(h, opts, func(binary string) {
			if seen[binary] {
				return
			}
			seen[binary] = true
			info, err := os.Stat(binary)
			if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0) {
				missing = append(missing, binary)
			}
		})
		if _, err := fmt.Fprintf(out, "Configuration: %s at %q MCP=%s hooks=%s\n", h.Provider, h.Path, mcpStatus(h), hooks); err != nil {
			return nil, err
		}
	}
	slices.Sort(missing)
	return missing, nil
}

func hookStatus(h Home, opts store.Options, check func(string)) string {
	file := map[string]string{"claude": "settings.json", "codex": "hooks.json", "agy": "config/hooks.json"}[h.Provider]
	key := "hooks"
	if h.Provider == "agy" {
		key = "cross-ping"
	}
	cfg, err := loadConfig(filepath.Join(h.Path, file))
	var doc map[string]json.RawMessage
	var events map[string][]json.RawMessage
	if err != nil || cfg.exists && json.Unmarshal(cfg.before, &doc) != nil ||
		doc[key] != nil && json.Unmarshal(doc[key], &events) != nil {
		return "unreadable"
	}
	found, want := 0, 0
	var absent []string
	for _, spec := range hookSpecs(h.Provider, opts) {
		if !spec.enabled {
			continue
		}
		want++
		matched := false
		for _, data := range events[spec.event] {
			var entry struct {
				hookInvocation
				Matcher string
				Hooks   []hookInvocation
			}
			if json.Unmarshal(data, &entry) != nil || entry.Matcher != spec.matcher {
				continue
			}
			handlers := entry.Hooks
			if h.Provider == "agy" && spec.matcher == "" {
				handlers = []hookInvocation{entry.hookInvocation}
			}
			for _, item := range handlers {
				cmd, ok := item.parse(h.Provider, runtime.GOOS == "windows")
				if ok && cmd.Provider == h.Provider && cmd.Home == h.Path && cmd.Role == spec.role &&
					(h.Provider != "agy" || cmd.Event == spec.event) {
					matched = true
					check(cmd.Binary)
				}
			}
		}
		if matched {
			found++
		} else {
			absent = append(absent, spec.event+"/"+spec.role)
		}
	}
	result := fmt.Sprintf("%d/%d", found, want)
	if len(absent) > 0 {
		result += " missing=" + strings.Join(absent, ",")
	}
	return result
}

// WrittenHookTimeout is the timeout of the cross-ping hook handler for event in home h's hooks
// file, so that a running hook keeps to what the host enforces; ok is false when none is found.
func WrittenHookTimeout(h Home, event string) (timeout time.Duration, ok bool) {
	file := map[string]string{"claude": "settings.json", "codex": "hooks.json", "agy": "config/hooks.json"}[h.Provider]
	cfg, err := loadConfig(filepath.Join(h.Path, file))
	if err != nil || !cfg.exists {
		return 0, false
	}
	var doc map[string]json.RawMessage
	key := "hooks"
	if h.Provider == "agy" {
		key = "cross-ping"
	}
	var events map[string][]json.RawMessage
	if json.Unmarshal(cfg.before, &doc) != nil || json.Unmarshal(doc[key], &events) != nil {
		return 0, false
	}
	windows := runtime.GOOS == "windows"
	var check func(entry json.RawMessage) bool
	check = func(entry json.RawMessage) bool {
		var obj struct {
			hookInvocation
			Hooks   []json.RawMessage `json:"hooks"`
			Timeout *float64          `json:"timeout"`
		}
		if json.Unmarshal(entry, &obj) != nil {
			return false
		}
		for _, inner := range obj.Hooks {
			if check(inner) {
				return true
			}
		}
		c, parsed := obj.hookInvocation.parse(h.Provider, windows)
		if !parsed || c.Role != "hook" || c.Provider != h.Provider || c.Home != h.Path || obj.Timeout == nil || *obj.Timeout <= 0 {
			return false
		}
		timeout, ok = time.Duration(*obj.Timeout*float64(time.Second)), true
		return true
	}
	for _, entry := range events[event] {
		if check(entry) {
			return timeout, true
		}
	}
	return 0, false
}
