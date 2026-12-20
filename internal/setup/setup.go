package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Home is a provider's config directory and the account label used for session names.
type Home struct {
	Provider       string `json:"provider"`
	Path           string `json:"path"`
	Name           string `json:"name"`
	AgyMCPWasEmpty bool   `json:"agyMcpWasEmpty,omitempty"`
}

func validHome(h Home) bool {
	return (h.Provider == "claude" || h.Provider == "codex" || h.Provider == "agy") && filepath.IsAbs(h.Path)
}

// ParseHomes extracts repeatable --home and its immediately following --home-name;
// other flags remain for the command's option parser.
func ParseHomes(action string, args []string) (homes []Home, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		flag, value, inline := strings.Cut(args[i], "=")
		flag = strings.ToLower(flag)
		if flag != "--home" && flag != "--home-name" {
			rest = append(rest, args[i])
			continue
		}
		if flag == "--home-name" || action != "enable" && action != "disable" {
			return nil, nil, fmt.Errorf("unexpected %s", flag)
		}
		if !inline {
			i++
			if i >= len(args) {
				return nil, nil, errors.New("--home needs a value")
			}
			value = args[i]
		}
		provider, path, _ := strings.Cut(value, ":")
		h := Home{Provider: provider, Path: path}
		if !validHome(h) {
			return nil, nil, fmt.Errorf("invalid provider or absolute path in --home %q", value)
		}
		if i+1 < len(args) {
			k, v, has := strings.Cut(args[i+1], "=")
			if strings.EqualFold(k, "--home-name") && action == "enable" {
				i++
				if !has {
					i++
					if i >= len(args) {
						return nil, nil, errors.New("--home-name needs a value")
					}
					v = args[i]
				}
				if strings.TrimSpace(v) == "" || strings.HasPrefix(v, "--") {
					return nil, nil, errors.New("--home-name needs an account name")
				}
				h.Name = v
			}
		}
		homes = append(homes, h)
	}
	return homes, rest, nil
}

func discoverHomes(action string, explicit []Home, registry *configFile, localOnly bool, report io.Writer) ([]Home, error) {
	var saved []Home
	if registry.exists {
		if err := json.Unmarshal(registry.before, &saved); err != nil {
			return nil, fmt.Errorf("%s: %w", registry.path, err)
		}
	}
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var result []Home
	type key struct{ provider, path string }
	positions := map[key]int{}
	required := map[key]bool{}
	add := func(h Home, allowMissing, automatic bool) error {
		if !validHome(h) {
			return fmt.Errorf("invalid provider home %q", h.Path)
		}
		path, err := filepath.EvalSymlinks(h.Path)
		if errors.Is(err, fs.ErrNotExist) && allowMissing {
			return nil
		}
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s must be a directory", path)
		}
		h.Path = path
		k := key{h.Provider, path}
		if !automatic {
			required[k] = true
		}
		if index, ok := positions[k]; ok {
			result[index].AgyMCPWasEmpty = result[index].AgyMCPWasEmpty || h.AgyMCPWasEmpty
			if h.Name != "" {
				result[index].Name = h.Name
			}
			return nil
		}
		if h.Name == "" {
			h.Name = filepath.Base(path)
		}
		positions[k] = len(result)
		result = append(result, h)
		return nil
	}
	for _, d := range []struct{ provider, dirname, env string }{{"claude", ".claude", "CLAUDE_CONFIG_DIR"}, {"codex", ".codex", "CODEX_HOME"}, {"agy", ".gemini", ""}} {
		if localOnly && action == "configure" {
			continue
		}
		path := os.Getenv(d.env)
		if path == "" {
			path = filepath.Join(user, d.dirname)
		}
		if err := add(Home{Provider: d.provider, Path: path, Name: d.provider}, true, true); err != nil {
			return nil, err
		}
	}
	for _, h := range saved {
		if err := add(h, action == "disable", false); err != nil {
			return nil, err
		}
	}
	seen := map[key]string{}
	for _, h := range explicit {
		if err := add(h, false, false); err != nil {
			return nil, err
		}
		path, err := filepath.EvalSymlinks(h.Path)
		if err != nil {
			return nil, err
		}
		k := key{h.Provider, path}
		if n, ok := seen[k]; ok && n != "" && h.Name != "" && n != h.Name {
			return nil, fmt.Errorf("conflicting names for %s", path)
		}
		if h.Name != "" {
			seen[k] = h.Name
		}
	}
	if action == "enable" && os.Getenv("CROSS_PING_SKIP_MCP") != "1" {
		result = slices.DeleteFunc(result, func(h Home) bool {
			if h.Provider == "agy" || required[key{h.Provider, h.Path}] {
				return false
			}
			_, err := providerBin(h.Provider)
			if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
				if h.Provider == "codex" {
					// Existing managed declarations can still be reconciled offline.
					cfg, err := loadConfig(filepath.Join(h.Path, "config.toml"))
					if err == nil && strings.Contains(string(cfg.before), blockStart) {
						if span, err := findCodexBlock(string(cfg.before)); err != nil || span != nil {
							return false
						}
					}
				}
				fmt.Fprintf(report, "Skipped %s at %s: provider CLI unavailable.\n", h.Provider, h.Path)
				return true
			}
			return false
		})
	}
	return result, nil
}

// Apply reconciles provider files for an already validated command and effective
// options. CLI owns gate/Slack/inbox lifecycle and reports partial failures.
// Explicit disable homes are cleanup targets only.
func Apply(ctx context.Context, action string, opts store.Options, explicit []Home, report io.Writer) error {
	return reconcile(ctx, action, opts, explicit, report, false, false)
}

// ApplyLocal reconciles installed local providers and opens the runtime gate
// after installation, including when only some target homes succeeded.
func ApplyLocal(ctx context.Context, action string, opts store.Options, explicit []Home, report io.Writer, confirmCodex bool) error {
	return reconcile(ctx, action, opts, explicit, report, true, confirmCodex)
}

func reconcile(ctx context.Context, action string, opts store.Options, explicit []Home, report io.Writer, localOnly, confirmCodex bool) error {
	if action != "enable" && action != "configure" && action != "disable" {
		return fmt.Errorf("unknown setup action %q", action)
	}
	if action == "configure" && len(explicit) != 0 {
		return errors.New("configure uses registered homes")
	}
	for _, list := range [][]string{opts.CodexApprove, opts.ClaudeAllow, opts.AgyAllow} {
		for _, tool := range list {
			if !store.IsApprovalTool(tool) {
				return fmt.Errorf("unknown approval tool %q", tool)
			}
		}
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err = filepath.EvalSymlinks(binary)
	if err != nil {
		return err
	}
	xhome, err := paths.Home()
	if err != nil {
		return err
	}
	return store.WithLock("setup", func() error {
		registry, err := loadConfig(filepath.Join(xhome, "homes.json"))
		if err != nil {
			return err
		}
		homes, err := discoverHomes(action, explicit, registry, localOnly, report)
		if err != nil {
			return err
		}
		if action == "enable" {
			if err = paths.Prepare(xhome); err != nil {
				return err
			}
			for i, h := range homes {
				if h.Provider == "agy" && !h.AgyMCPWasEmpty && os.Getenv("CROSS_PING_SKIP_MCP") != "1" {
					info, err := os.Lstat(filepath.Join(h.Path, "config", "mcp_config.json"))
					homes[i].AgyMCPWasEmpty = err == nil && info.Mode().IsRegular() && info.Size() == 0
				}
			}
			data, err := json.MarshalIndent(homes, "", "  ")
			if err != nil {
				return err
			}
			registry.after = append(data, '\n')
			if err = registry.save(); err != nil {
				return err
			}
		}
		if len(homes) == 0 && action == "enable" {
			fmt.Fprintln(report, "No available provider homes found. Start an installed provider once, then rerun enable.")
		}
		var failures []error
		for _, h := range homes {
			if err := applyHome(ctx, h, action, opts, binary, report, confirmCodex); err != nil {
				failures = append(failures, fmt.Errorf("%s at %s: %w", h.Provider, h.Path, err))
				continue
			}
			if action == "disable" {
				fmt.Fprintf(report, "Removed cross-ping integrations from %s at %s.\n", h.Provider, h.Path)
			} else {
				fmt.Fprintf(report, "Configured %s at %s.\n", h.Provider, h.Path)
			}
			if action == "enable" && h.Provider == "codex" {
				fmt.Fprintln(report, "Restart Codex and trust the cross-ping hooks in /hooks.")
				if opts.Wake && os.Getenv("CROSS_PING_SKIP_MCP") != "1" {
					bin, _ := providerBin("codex")
					if proc.ProbeCodexQueue(bin).Status != proc.QueueSupported {
						fmt.Fprintln(report, "Codex queue is unavailable. Messages will wait in the inbox.")
					}
				}
			}
			if action == "enable" && h.Provider == "claude" {
				fmt.Fprintln(report, "Restart Claude to load the cross-ping MCP tools.")
			}
			if action == "enable" && appHome(h) {
				fmt.Fprintln(report, "Restart the Antigravity App to load the cross-ping Sidecar.")
			}
		}
		if localOnly && action != "disable" && (len(homes) == 0 || len(failures) < len(homes)) {
			if err := store.SetEnabled(true, opts); err != nil {
				failures = append(failures, err)
			}
		}
		if action == "disable" && len(failures) == 0 && registry.exists {
			return os.Remove(registry.path)
		}
		return errors.Join(failures...)
	})
}

func applyHome(ctx context.Context, h Home, action string, opts store.Options, binary string, report io.Writer, confirmCodex bool) error {
	hookFile := map[string]string{"claude": "settings.json", "codex": "hooks.json", "agy": "config/hooks.json"}[h.Provider]
	known := map[string]bool{binary: true}
	var pending []*configFile
	var failures []error
	prepare := func(name string, edit func(*orderedObject) error) {
		f, err := loadConfig(filepath.Join(h.Path, name))
		if err == nil {
			if h.Provider == "agy" && name == "config/mcp_config.json" {
				err = editAgyMCPFile(f, h.AgyMCPWasEmpty, action, edit)
			} else {
				err = f.edit(edit)
			}
		}
		if err != nil {
			failures = append(failures, err)
			return
		}
		pending = append(pending, f)
	}
	prepare(hookFile, func(obj *orderedObject) error {
		hooks := hookEdit{home: h, binary: binary, file: hookFile, report: report, knownBinaries: known}
		if err := hooks.apply(obj, action, hookSpecs(h.Provider, opts)); err != nil {
			return err
		}
		if h.Provider == "claude" {
			return editAllows(obj, h.Provider, action, opts.ClaudeAllow)
		}
		return nil
	})
	if action == "disable" && h.Provider != "claude" && len(pending) > 0 {
		// A hooks file left as an empty object holds nothing but what disable removed: delete it
		// instead of leaving "{}" behind. Claude's settings.json is a
		// general settings file and stays.
		if f := pending[len(pending)-1]; f.path == filepath.Join(h.Path, hookFile) && f.exists && !bytes.Equal(f.before, f.after) && string(bytes.TrimSpace(f.after)) == "{}" {
			f.remove = true
		}
	}
	server := desiredServer(binary, h.Provider == "agy")
	skip := os.Getenv("CROSS_PING_SKIP_MCP") == "1"
	if h.Provider == "agy" {
		if !skip {
			prepare("config/mcp_config.json", func(o *orderedObject) error { return editAgyServer(o, action, server, known) })
		}
		prepare("antigravity-cli/settings.json", func(o *orderedObject) error { return editAllows(o, h.Provider, action, opts.AgyAllow) })
		if appHome(h) {
			files, err := sidecarFiles(h, action, binary)
			if err != nil {
				failures = append(failures, err)
			}
			pending = append(pending, files...)
		}
	}
	if len(failures) > 0 && action != "disable" {
		return errors.Join(failures...)
	}
	if !skip {
		var err error
		switch h.Provider {
		case "claude":
			err = applyClaudeServer(ctx, h, action, server, known)
		case "codex":
			err = applyCodexServer(ctx, h, action, server, opts.CodexApprove, report, confirmCodex)
		}
		if err != nil {
			if action != "disable" {
				return err
			}
			failures = append(failures, err)
		}
	}
	for _, f := range pending {
		if err := f.save(); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// agy 1.5.25 creates a zero-byte MCP file before the first server is added.
// Preserve its representation on removal, but only when our edit emptied it.
func editAgyMCPFile(f *configFile, wasEmpty bool, action string, edit func(*orderedObject) error) error {
	blank := f.exists && len(f.before) == 0
	if blank {
		f.after = []byte("{}")
	}
	if err := f.edit(edit); err != nil {
		return err
	}
	if blank && bytes.Equal(f.after, []byte("{}")) ||
		wasEmpty && action == "disable" && !bytes.Equal(f.before, f.after) && bytes.Equal(bytes.TrimSpace(f.after), []byte("{}")) {
		f.after = nil
	}
	return nil
}

func registeredHomes() ([]Home, error) {
	root, err := paths.Home()
	if err != nil {
		return nil, err
	}
	registry, err := loadConfig(filepath.Join(root, "homes.json"))
	if err != nil || !registry.exists {
		return nil, err
	}
	var homes []Home
	if err = json.Unmarshal(registry.before, &homes); err != nil {
		return nil, err
	}
	return homes, nil
}

// RegisteredHome resolves the account label using the same canonical home stored by enable.
func RegisteredHome(provider, dir string) (Home, bool, error) {
	homes, err := registeredHomes()
	if err != nil {
		return Home{}, false, err
	}
	for _, h := range homes {
		if h.Provider == provider && h.Path == dir {
			return h, true, nil
		}
	}
	return Home{}, false, nil
}
