package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
)

type serverEntry struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env,omitempty"`
}

func providerBin(name string) (string, error) {
	if forced := os.Getenv("CROSS_PING_" + strings.ToUpper(name) + "_BIN"); forced != "" {
		if !filepath.IsAbs(forced) {
			return "", fmt.Errorf("%s binary override must be absolute", name)
		}
		if runtime.GOOS == "windows" && (name == "codex" || name == "claude") && !strings.EqualFold(filepath.Ext(forced), ".exe") {
			return "", fmt.Errorf("CROSS_PING_%s_BIN must point to native %s.exe on Windows.", strings.ToUpper(name), name)
		}
		return exec.LookPath(forced)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	shims := filepath.Join(home, ".cc-pets", "shims")
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) == shims {
			continue
		}
		var bin string
		if name == "codex" {
			bin = proc.CodexInDir(dir)
			if bin == "" {
				continue
			}
		} else if runtime.GOOS == "windows" && name == "claude" {
			bin = windowsClaudeInDir(dir)
			if bin == "" {
				continue
			}
		} else {
			bin, err = exec.LookPath(filepath.Join(dir, name))
			if err != nil {
				continue
			}
		}
		real, err := filepath.EvalSymlinks(bin)
		if err != nil || filepath.Dir(real) == shims || strings.HasSuffix(filepath.Base(real), "-with-pet") {
			continue
		}
		return bin, nil
	}
	return "", exec.ErrNotFound
}

// Current official npm installs put the native image at the package's bin
// entry. An install with disabled lifecycle scripts may still have a small
// text placeholder there. Never execute that file or the .cmd wrapper.
func windowsClaudeInDir(dir string) string {
	if bin, err := exec.LookPath(filepath.Join(dir, "claude.exe")); err == nil {
		return bin
	}
	modules := filepath.Join(dir, "node_modules")
	if strings.EqualFold(filepath.Base(dir), ".bin") && strings.EqualFold(filepath.Base(filepath.Dir(dir)), "node_modules") {
		modules = filepath.Dir(dir)
	}
	path := filepath.Join(modules, "@anthropic-ai", "claude-code", "bin", "claude.exe")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var magic [2]byte
	if _, err = io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "MZ" {
		return ""
	}
	return path
}

func desiredServer(binary string, agy bool) serverEntry {
	s := serverEntry{Command: binary, Args: []string{"mcp"}, Env: map[string]string{}}
	if agy {
		s.Args = append(s.Args, "--provider", "agy")
	}
	for _, k := range []string{"CROSS_PING_HOME", "CROSS_PING_STATE_DIR"} {
		if v := os.Getenv(k); v != "" {
			s.Env[k] = v
		}
	}
	if codex, err := providerBin("codex"); err == nil {
		s.Env["CROSS_PING_CODEX_BIN"] = codex
	}
	return s
}

// providerTimeout bounds one provider CLI call; the first one after a boot can be slow.
var providerTimeout = 60 * time.Second

func runProvider(ctx context.Context, bin, home string, env []string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Dir = home
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) && err != nil {
		// The killed process otherwise hides the timeout: on Windows it reads "exit status 1".
		return nil, fmt.Errorf("%s mcp %s at %s: timed out after %v", filepath.Base(bin), args[1], home, providerTimeout)
	}
	if err != nil {
		// Report the provider's own reason: its first stderr line, cut to 200 characters.
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			if r := []rune(line); len(r) > 200 {
				line = string(r[:200])
			}
			if line != "" {
				return nil, fmt.Errorf("%s mcp %s at %s: %w: %s", filepath.Base(bin), args[1], home, err, line)
			}
		}
		return nil, fmt.Errorf("%s mcp %s at %s: %w", filepath.Base(bin), args[1], home, err)
	}
	return out, nil
}

func addServerArgs(provider string, s serverEntry) []string {
	args := []string{"mcp", "add"}
	envFlag := "--env"
	if provider == "claude" {
		args = append(args, "--scope", "user")
		envFlag = "-e"
	}
	args = append(args, "cross-ping")
	for _, k := range []string{"CROSS_PING_HOME", "CROSS_PING_STATE_DIR", "CROSS_PING_CODEX_BIN"} {
		if v, ok := s.Env[k]; ok {
			args = append(args, envFlag, k+"="+v)
		}
	}
	return append(append(args, "--", s.Command), s.Args...)
}

// Claude's user-scope file depends on whether CLAUDE_CONFIG_DIR is set,
// including when it names the same physical directory as the default.
type claudeMCPTarget struct {
	file     string
	override string
}

func (t claudeMCPTarget) environment() []string {
	const key = "CLAUDE_CONFIG_DIR"
	env := slices.DeleteFunc(os.Environ(), func(pair string) bool {
		name, _, _ := strings.Cut(pair, "=")
		return name == key || runtime.GOOS == "windows" && strings.EqualFold(name, key)
	})
	if t.override != "" {
		env = append(env, key+"="+t.override)
	}
	return env
}

func claudeMCPTargets(home string, removing bool) ([]claudeMCPTarget, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	target, err := os.Stat(home)
	if err != nil {
		return nil, err
	}
	defaultDir, err := os.Stat(filepath.Join(userHome, ".claude"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	explicit := claudeMCPTarget{file: filepath.Join(home, ".claude.json"), override: home}
	if defaultDir == nil || !os.SameFile(defaultDir, target) {
		return []claudeMCPTarget{explicit}, nil
	}
	implicit := claudeMCPTarget{file: filepath.Join(userHome, ".claude.json")}
	if removing {
		// A user may uninstall from a different shell or have enabled in both modes.
		return []claudeMCPTarget{implicit, explicit}, nil
	}
	if override := os.Getenv("CLAUDE_CONFIG_DIR"); override != "" {
		info, err := os.Stat(override)
		if err == nil && os.SameFile(info, target) {
			return []claudeMCPTarget{explicit}, nil
		}
	}
	return []claudeMCPTarget{implicit}, nil
}

// Claude owns the serialization of its user-scope MCP file.
func readClaudeServer(file string) (*serverEntry, error) {
	cfg, err := loadConfig(file)
	if err != nil || !cfg.exists {
		return nil, err
	}
	obj, err := readJSONObject(cfg.before)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	value := obj.get("mcpServers")
	if value == nil {
		return nil, nil
	}
	servers, err := readJSONObject(value)
	if err != nil {
		return nil, err
	}
	record := servers.get("cross-ping")
	if record == nil {
		return nil, nil
	}
	var s serverEntry
	if err = json.Unmarshal(record, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func applyClaudeServer(ctx context.Context, home Home, action string, s serverEntry, known map[string]bool) error {
	targets, err := claudeMCPTargets(home.Path, action == "disable")
	if err != nil {
		return err
	}
	var failures []error
	for _, target := range targets {
		if err := applyClaudeTarget(ctx, home, action, s, known, target); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", target.file, err))
		}
	}
	return errors.Join(failures...)
}

func applyClaudeTarget(ctx context.Context, home Home, action string, s serverEntry, known map[string]bool, target claudeMCPTarget) error {
	file := target.file
	current, err := readClaudeServer(file)
	if err != nil {
		return err
	}
	if current != nil && (!known[current.Command] || !slices.Equal(current.Args, s.Args)) {
		if action == "disable" {
			return nil
		}
		return errors.New("Claude user MCP name cross-ping is already in use")
	}
	if action == "configure" || action == "disable" && current == nil {
		return nil
	}
	if current != nil && action == "enable" && current.Command == s.Command && maps.Equal(current.Env, s.Env) {
		return nil
	}
	bin, err := providerBin("claude")
	if err != nil {
		return err
	}
	env := target.environment()
	if current != nil {
		if _, err = runProvider(ctx, bin, home.Path, env, "mcp", "remove", "--scope", "user", "cross-ping"); err != nil {
			return err
		}
	}
	if action == "enable" {
		if _, err = runProvider(ctx, bin, home.Path, env, addServerArgs("claude", s)...); err != nil {
			return err
		}
	}
	after, err := readClaudeServer(file)
	if err != nil {
		return err
	}
	if action == "disable" && after == nil {
		return nil
	}
	if action == "enable" && after != nil && after.Command == s.Command && slices.Equal(after.Args, s.Args) && maps.Equal(after.Env, s.Env) {
		return nil
	}
	return errors.New("could not verify the Claude user MCP registration")
}

func editAgyServer(o *orderedObject, action string, s serverEntry, known map[string]bool) error {
	return editChild(o, "mcpServers", func(servers *orderedObject) error {
		cur := servers.get("cross-ping")
		if cur != nil {
			var old serverEntry
			if json.Unmarshal(cur, &old) != nil || !known[old.Command] || !slices.Equal(old.Args, s.Args) {
				if action == "disable" {
					return nil
				}
				return errors.New("agy MCP name cross-ping is already in use")
			}
		}
		switch action {
		case "enable":
			// Preserve additional user fields and environment entries during repair.
			if cur == nil {
				servers.set("cross-ping", raw(s))
				return nil
			}
			next, err := editJSONObject(cur, func(obj *orderedObject) error {
				obj.set("command", raw(s.Command))
				return editChild(obj, "env", func(env *orderedObject) error {
					for _, k := range []string{"CROSS_PING_HOME", "CROSS_PING_STATE_DIR", "CROSS_PING_CODEX_BIN"} {
						if val, ok := s.Env[k]; ok {
							env.set(k, raw(val))
						} else {
							env.set(k, nil)
						}
					}
					return nil
				})
			})
			if err != nil {
				return err
			}
			if !sameJSON(cur, next) {
				servers.set("cross-ping", next)
			}
		case "disable":
			servers.set("cross-ping", nil)
		}
		return nil
	})
}

// read the checked declaration, retaining the provider-generated server and env tables.
func baseDeclaration(span *blockSpan) string {
	lines := strings.Split(strings.ReplaceAll(span.body, "\r\n", "\n"), "\n")
	var kept []string
	tools := false
	for _, line := range lines {
		if line == blockStart || line == blockEnd || strings.HasPrefix(line, "# cross-ping separator=") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			tools = strings.HasPrefix(line, "[mcp_servers.cross-ping.tools.")
		}
		if !tools {
			kept = append(kept, line)
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func runCodex(ctx context.Context, bin, home string, args ...string) ([]byte, error) {
	return runProvider(ctx, bin, home, append(os.Environ(), "CODEX_HOME="+home), args...)
}

func mcpStatus(h Home) string {
	if h.Provider == "codex" {
		cfg, err := loadConfig(filepath.Join(h.Path, "config.toml"))
		if err != nil {
			return "unreadable"
		}
		span, _, err := inspectCodexConfig(string(cfg.before))
		if err != nil {
			return "conflict"
		}
		if span != nil {
			return "managed"
		}
		return "missing"
	}
	file := filepath.Join(h.Path, "config", "mcp_config.json")
	args := []string{"mcp", "--provider", "agy"}
	if h.Provider == "claude" {
		targets, err := claudeMCPTargets(h.Path, false)
		if err != nil {
			return "unreadable"
		}
		file, args = targets[0].file, []string{"mcp"}
	}
	entry, err := readClaudeServer(file)
	if err != nil {
		return "unreadable"
	}
	if entry == nil {
		return "missing"
	}
	if entry.Command == "" || !slices.Equal(entry.Args, args) {
		return "conflict"
	}
	return "present"
}

func applyCodexServer(ctx context.Context, home Home, action string, s serverEntry, allowed []string, report io.Writer, confirmCodex bool) error {
	f, err := loadConfig(filepath.Join(home.Path, "config.toml"))
	if err != nil {
		return err
	}
	doc := string(f.before)
	span, manualGrant, inspectErr := inspectCodexConfig(doc)
	if inspectErr != nil && action == "enable" {
		if original, tools := codexApprovalRepair(doc); tools != nil {
			if !confirmCodex || !slices.Equal(tools, allowed) {
				return fmt.Errorf("%w. Review Codex auto-approvals. To manage these tools and reinstall hooks for all registered Codex homes, run cross-ping enable --codex-approve %s", inspectErr, strings.Join(tools, ","))
			}
			doc = original
			span, manualGrant, inspectErr = inspectCodexConfig(doc)
		}
	}
	if manualGrant {
		fmt.Fprintf(report, "Manual share_files approval in %s was left in place. Cross-ping never auto-approves this tool.\n", f.path)
	}
	if action == "disable" && span == nil {
		// Ignore unrelated declarations only when the markers really are absent.
		_, err := findCodexBlock(doc)
		return err
	}
	if inspectErr != nil {
		return inspectErr
	}
	bin, lookup := providerBin("codex")
	if lookup != nil && !errors.Is(lookup, exec.ErrNotFound) && !errors.Is(lookup, os.ErrNotExist) {
		return lookup
	}
	if lookup != nil && runtime.GOOS == "windows" && action != "disable" {
		return errors.New("Native Codex is unavailable. Set CROSS_PING_CODEX_BIN to the installed codex.exe and retry.")
	}
	if lookup != nil {
		fmt.Fprintln(report, "Codex CLI unavailable. Skipped MCP registration check.")
	}
	var declaration string
	if action != "disable" {
		if action == "enable" && lookup == nil {
			stage, err := os.MkdirTemp("", "cross-ping-codex-*")
			if err != nil {
				return err
			}
			defer os.RemoveAll(stage)
			if _, err = runCodex(ctx, bin, stage, addServerArgs("codex", s)...); err != nil {
				return err
			}
			data, err := os.ReadFile(filepath.Join(stage, "config.toml"))
			if err != nil {
				return err
			}
			declaration = strings.TrimSpace(string(data))
			if declaration == "" {
				return errors.New("Codex generated an empty MCP declaration")
			}
		} else if span != nil {
			declaration = baseDeclaration(span)
		} else {
			if err = checkCodexDeclarations(doc, false); err != nil {
				return err
			}
			if action == "configure" && lookup == nil {
				return errors.New("Codex MCP registration is missing; rerun enable")
			}
			return nil
		}
		for _, tool := range allowed {
			declaration += "\n\n[mcp_servers.cross-ping.tools." + tool + "]\napproval_mode = \"approve\""
		}
	}
	next, err := setCodexBlock(doc, declaration)
	if err != nil {
		return err
	}
	f.after = []byte(next)
	if err = f.save(); err != nil {
		return err
	}
	if action == "disable" && manualGrant {
		// Codex rejects a retained tool-only table as a server without a transport.
		// The preflight ruled out other server declarations; verify the exact
		// result, including all user-owned bytes, directly in this case.
		actual, err := os.ReadFile(f.path)
		if err != nil {
			return err
		}
		if string(actual) != next {
			return fmt.Errorf("%s changed during removal; retry disable", f.path)
		}
		return nil
	}
	if lookup != nil {
		return nil
	}
	if action == "disable" {
		out, err := runCodex(ctx, bin, home.Path, "mcp", "list", "--json")
		if err != nil {
			return err
		}
		var servers []struct{ Name string }
		if err = json.Unmarshal(out, &servers); err != nil {
			return err
		}
		for _, item := range servers {
			if item.Name == "cross-ping" {
				return errors.New("Codex still lists cross-ping")
			}
		}
		return nil
	}
	out, err := runCodex(ctx, bin, home.Path, "mcp", "get", "cross-ping", "--json")
	if err != nil {
		return err
	}
	var entry struct{ Transport serverEntry }
	if err = json.Unmarshal(out, &entry); err != nil {
		return err
	}
	if !slices.Equal(entry.Transport.Args, s.Args) || (action == "enable" && entry.Transport.Command != s.Command) {
		return errors.New("could not verify the Codex MCP registration")
	}
	return nil
}
