package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

func enabledFile() (string, error) {
	home, err := paths.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "enabled.json"), nil
}

// Enabled reports whether <home>/enabled.json exists.
func Enabled() bool {
	path, err := enabledFile()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// savedOptions is the stored form; the switches are pointers so that only an explicit false turns
// them off.
type savedOptions struct {
	CodexApprove []string `json:"codexApprove"`
	ClaudeAllow  []string `json:"claudeAllow"`
	AgyAllow     []string `json:"agyAllow"`
	Wake         *bool    `json:"wake"`
	EditGuard    *bool    `json:"editGuard"`
}

// DefaultOptions are the options of a disabled cross-ping.
func DefaultOptions() Options {
	return Options{CodexApprove: []string{}, ClaudeAllow: []string{}, AgyAllow: []string{}, Wake: true, EditGuard: true}
}

// CurrentOptions returns the normalized saved options, or the defaults when cross-ping is disabled.
func CurrentOptions() Options {
	path, err := enabledFile()
	if err != nil || !Enabled() {
		return DefaultOptions()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultOptions()
	}
	var saved savedOptions
	if json.Unmarshal(data, &saved) != nil {
		return DefaultOptions()
	}
	return normalize(saved)
}

func normalize(saved savedOptions) Options {
	o := DefaultOptions()
	o.CodexApprove = knownTools(saved.CodexApprove)
	o.ClaudeAllow = knownTools(saved.ClaudeAllow)
	o.AgyAllow = knownTools(saved.AgyAllow)
	o.Wake = saved.Wake == nil || *saved.Wake
	o.EditGuard = saved.EditGuard == nil || *saved.EditGuard
	return o
}

// allTools lists every tool in group order.
func allTools() []string {
	var tools []string
	for _, group := range ToolGroups {
		tools = append(tools, group.Tools...)
	}
	// Saving creates files in the workspace and is enabled for unattended use
	// only when explicitly named, independent of existing approval groups.
	return append(tools, "save_attachments")
}

// IsApprovalTool reports whether setup may grant an explicitly named tool.
func IsApprovalTool(name string) bool {
	return name != "share_files" && slices.Contains(allTools(), name)
}

// knownTools keeps the known tools of names, in group order.
func knownTools(names []string) []string {
	wanted := map[string]bool{}
	for _, name := range names {
		wanted[name] = true
	}
	tools := []string{}
	for _, tool := range allTools() {
		if wanted[tool] {
			tools = append(tools, tool)
		}
	}
	return tools
}

// SetEnabled writes the normalized options with enabledAt to <home>/enabled.json, or deletes the
// file; a missing file is not an error.
func SetEnabled(on bool, o Options) error {
	path, err := enabledFile()
	if err != nil {
		return err
	}
	if !on {
		return WithLock("chatgpt", func() error {
			if err := removeFile(path); err != nil {
				return err
			}
			root, err := paths.StateDir()
			if err != nil {
				return err
			}
			return removeFile(filepath.Join(root, "chatgpt.json"))
		})
	}
	if err := paths.Prepare(filepath.Dir(path)); err != nil {
		return err
	}
	normalized := normalize(savedOptions{CodexApprove: o.CodexApprove, ClaudeAllow: o.ClaudeAllow, AgyAllow: o.AgyAllow,
		Wake: &o.Wake, EditGuard: &o.EditGuard})
	return WriteJSON(path, struct {
		Options
		EnabledAt int64 `json:"enabledAt"`
	}{normalized, now()})
}

// ParseToolList parses a comma-separated list of tool groups and tools for flag.
func ParseToolList(value, flag string) ([]string, error) {
	wanted := map[string]bool{}
	var unknown []string
	tools := allTools()
	for _, raw := range strings.Split(value, ",") {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		found := false
		for _, group := range ToolGroups {
			if group.Name == item {
				for _, tool := range group.Tools {
					wanted[tool] = true
				}
				found = true
			}
		}
		for _, tool := range tools {
			if tool == item {
				wanted[tool], found = true, true
			}
		}
		if !found {
			unknown = append(unknown, item)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("%s only accepts groups view, send, reserve, name or tools %s, got: %s.",
			flag, strings.Join(tools, ", "), strings.Join(unknown, ", "))
	}
	var names []string
	for tool := range wanted {
		names = append(names, tool)
	}
	return knownTools(names), nil
}

// ParseSwitch parses an on/off value for flag.
func ParseSwitch(value, flag string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "on", "true", "1", "yes":
		return true, nil
	case "off", "false", "0", "no":
		return false, nil
	}
	return false, fmt.Errorf("%s only accepts on or off, got: %s.", flag, value)
}

// Option keys accepted by MergeOptions, with the flag named in errors.
var optionFlags = map[string]string{
	"approve": "--approve", "codexApprove": "--codex-approve", "claudeAllow": "--claude-allow",
	"agyAllow": "--agy-allow", "wake": "--wake", "editGuard": "--edit-guard",
}

// MergeOptions applies command-line values, keyed as in optionFlags, to base; keys not given keep
// their value, and approve sets all three tool lists.
func MergeOptions(base Options, flags map[string]string) (Options, error) {
	next := normalize(savedOptions{CodexApprove: base.CodexApprove, ClaudeAllow: base.ClaudeAllow, AgyAllow: base.AgyAllow,
		Wake: &base.Wake, EditGuard: &base.EditGuard})
	for key := range flags {
		if _, ok := optionFlags[key]; !ok {
			return Options{}, fmt.Errorf("unknown option %q", key)
		}
	}
	// approve first, so a provider-specific list given with it wins.
	for _, key := range []string{"approve", "codexApprove", "claudeAllow", "agyAllow", "wake", "editGuard"} {
		value, given := flags[key]
		if !given {
			continue
		}
		flag := optionFlags[key]
		switch key {
		case "wake", "editGuard":
			on, err := ParseSwitch(value, flag)
			if err != nil {
				return Options{}, err
			}
			if key == "wake" {
				next.Wake = on
			} else {
				next.EditGuard = on
			}
		default:
			tools, err := ParseToolList(value, flag)
			if err != nil {
				return Options{}, err
			}
			switch key {
			case "approve":
				next.CodexApprove, next.ClaudeAllow, next.AgyAllow = tools, tools, tools
			case "codexApprove":
				next.CodexApprove = tools
			case "claudeAllow":
				next.ClaudeAllow = tools
			case "agyAllow":
				next.AgyAllow = tools
			}
		}
	}
	return next, nil
}
