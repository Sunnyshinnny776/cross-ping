// Package proc probes processes: liveness, arguments, terminal, start time and the provider host of
// the calling process.
package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Canonical provider identifiers.
const (
	ProviderClaude  = "claude"
	ProviderCodex   = "codex"
	ProviderChatGPT = "chatgpt"
	ProviderAgy     = "agy"
)

// providers in the order host detection checks them.
var providers = []string{ProviderClaude, ProviderCodex, ProviderAgy}

// maxAncestors bounds the host search.
const maxAncestors = 12

// Tty returns the controlling terminal name of pid, such as "ttys003", or "".
func Tty(pid int) string {
	if pid <= 1 {
		return ""
	}
	return tty(pid)
}

// FindHost walks at most 12 processes, starting with start itself, and returns the nearest one that
// is the Antigravity desktop app's agent host or whose arguments match a provider.
// CROSS_PING_AGENT=<provider>:<pid> replaces the search only in crossping_test builds.
func FindHost(start int) (provider string, pid int, ok bool) {
	if provider, pid, ok := hostOverride(); ok {
		return provider, pid, true
	}
	// Windows keeps the original parent PID even after the parent exits. Check
	// the first edge too when a hook or MCP server begins at its own parent.
	if runtime.GOOS == "windows" && start == os.Getppid() {
		if p, ok := parent(os.Getpid()); !ok || p != start {
			return "", 0, false
		}
	}
	return findHost(start, parent, hostArguments, AppHost)
}

func findHost(start int, parentOf func(int) (int, bool), argsOf func(int) ([]string, bool), isApp func(int) bool) (string, int, bool) {
	pid := start
	for depth := 0; depth < maxAncestors && pid > 1; depth++ {
		if isApp(pid) {
			return ProviderAgy, pid, true
		}
		argv, readable := argsOf(pid)
		if !readable {
			return "", 0, false
		}
		// Keep executors out of the Codex hook and PID fallback paths,
		// including when their desktop origin cannot be verified.
		if MatchesProvider(ProviderCodex, argv) && executorArgs(argv) != nil {
			return ProviderChatGPT, pid, true
		}
		for _, provider := range providers {
			if MatchesProvider(provider, argv) {
				return provider, daemonSupervisor(provider, pid, argv, parentOf, argsOf), true
			}
		}
		next, ok := parentOf(pid)
		if !ok {
			return "", 0, false
		}
		pid = next
	}
	return "", 0, false
}

// The desktop app can pass global options before the Codex subcommand.
func executorArgs(argv []string) []string {
	if len(argv) < 2 {
		return nil
	}
	args := argv[1:]
	for len(args) > 0 {
		switch args[0] {
		case "-c", "--config", "--enable", "--disable":
			if len(args) < 2 {
				return nil
			}
			args = args[2:]
		case "exec-server":
			return args
		default:
			return nil
		}
	}
	return nil
}

func chatGPTExecutor(image string, argv []string) bool {
	const path = "/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
	return (image == "/Applications/Codex.app"+path || image == "/Applications/ChatGPT.app"+path) &&
		slices.Contains(executorArgs(argv), "--remote")
}

// ChatGPTExecutor verifies the actual executable independently of argv[0].
func ChatGPTExecutor(pid int) bool {
	image, ok := executablePath(pid)
	if !ok {
		return false
	}
	argv, ok := Arguments(pid)
	return ok && chatGPTExecutor(image, argv)
}

// daemonSupervisor returns the supervisor that started a Codex app-server (`codex app-server daemon
// …`), else pid itself. Codex CLI sessions run in that shared app-server, which the supervisor
// replaces with a new process on every update; the supervisor stays, so it stands for their host.
func daemonSupervisor(provider string, pid int, argv []string, parentOf func(int) (int, bool), argsOf func(int) ([]string, bool)) int {
	if provider != ProviderCodex || len(argv) < 2 || argv[1] != "app-server" {
		return pid
	}
	next, ok := parentOf(pid)
	if !ok || next <= 1 {
		return pid
	}
	if parentArgv, ok := argsOf(next); ok && len(parentArgv) > 2 && MatchesProvider(ProviderCodex, parentArgv) &&
		parentArgv[1] == "app-server" && parentArgv[2] == "daemon" {
		return next
	}
	return pid
}

var (
	claudePackage = "@anthropic-ai/claude-code/"
	codexVendor   = regexp.MustCompile(`/codex-[a-z0-9-]+/vendor/`)
)

// MatchesProvider reports whether argv belongs to provider, judged by the executable (argv[0]) and,
// for an npm-installed Claude Code, the script (argv[1]); a provider name in later arguments does
// not count.
func MatchesProvider(provider string, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	executable := slashes(argv[0])
	second := ""
	if len(argv) > 1 {
		second = slashes(argv[1])
	}
	base := baseName(executable)
	switch provider {
	case ProviderClaude:
		return base == "claude" || strings.Contains(executable, claudePackage) || strings.Contains(second, claudePackage)
	case ProviderCodex:
		return base == "codex" || codexVendor.MatchString(executable)
	case ProviderAgy:
		if base == "agy" {
			return true
		}
		configured := os.Getenv("CROSS_PING_AGY_BIN")
		return configured != "" && base == baseName(slashes(configured))
	}
	return false
}

// HostName is the base name of argv[0], which registration stores once the host has been verified.
func HostName(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return baseName(slashes(argv[0]))
}

// AppHostName is the hostName stored for a session whose host is the Antigravity desktop app's
// agent process.
const AppHostName = "Antigravity App"

// appExecutables are the executable path suffixes of the Antigravity desktop app's agent host per
// platform.
var appExecutables = map[string]string{
	"darwin":  "/Antigravity.app/Contents/Resources/bin/language_server",
	"windows": `\Antigravity\resources\bin\language_server.exe`,
}

// AppHost reports whether pid runs the Antigravity desktop app's agent host, judged by the
// executable path the operating system reports and never by the arguments, which the process can
// rewrite.
func AppHost(pid int) bool {
	path, ok := executablePath(pid)
	return ok && appExecutable(runtime.GOOS, path)
}

func appExecutable(goos, path string) bool {
	suffix := appExecutables[goos]
	switch goos {
	case "darwin":
		return strings.HasPrefix(path, "/") && strings.HasSuffix(path, suffix)
	case "windows":
		return len(path) > len(suffix) && strings.EqualFold(path[len(path)-len(suffix):], suffix)
	}
	return false
}

func slashes(path string) string { return strings.ReplaceAll(path, `\`, "/") }

// baseName is the last path component without a Windows ".exe" suffix.
func baseName(path string) string {
	if index := strings.LastIndex(path, "/"); index >= 0 {
		path = path[index+1:]
	}
	if len(path) > 4 && strings.EqualFold(path[len(path)-4:], ".exe") {
		path = path[:len(path)-4]
	}
	return path
}

// Outcomes of ProbeCodexQueue.
const (
	QueueSupported   = "supported"
	QueueUnsupported = "unsupported"
	QueueMissing     = "missing"
	QueueUnknown     = "unknown"
)

// CodexQueueProbe is the result of probing `codex queue` support.
type CodexQueueProbe struct {
	Status     string // one of the Queue* constants
	Executable string
	Version    string // first line of `codex --version`, may be empty
}

// probeTimeout bounds each command of the probe.
var probeTimeout = 10 * time.Second

// ProbeCodexQueue probes exe for `codex queue` support. Older Codex versions treat the unknown
// subcommand as interactive arguments and print the general help, so support is judged by whether
// the help mentions --thread and --message. The result only informs reports.
func ProbeCodexQueue(exe string) CodexQueueProbe {
	result := CodexQueueProbe{Executable: exe}
	if exe == "" {
		result.Status = QueueMissing
		return result
	}
	if _, err := os.Stat(exe); err != nil {
		result.Status = QueueMissing
		return result
	}
	if out, ok := runProbe(exe, "--version"); ok {
		result.Version, _, _ = strings.Cut(strings.TrimSpace(out), "\n")
		result.Version = strings.TrimSpace(result.Version)
	}
	help, ok := runProbe(exe, "queue", "--help")
	switch {
	case !ok:
		result.Status = QueueUnknown
	case strings.Contains(help, "--thread") && strings.Contains(help, "--message"):
		result.Status = QueueSupported
	default:
		result.Status = QueueUnsupported
	}
	return result
}

// runProbe runs exe with args; ok is false when it could not start or timed out. The output is
// stdout on success, stdout followed by stderr otherwise.
func runProbe(exe string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, exe, args...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return "", false
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return "", false
	}
	if err != nil {
		return stdout.String() + stderr.String(), true
	}
	return stdout.String(), true
}

// ErrCodexNotFound reports that no codex executable could be located.
var ErrCodexNotFound = errors.New("codex executable not found")

// FindCodex locates the codex executable used for delivery: CROSS_PING_CODEX_BIN, else the first
// codex on PATH outside CC Pets' shim directory, else the executable of a codex host this process
// runs under.
func FindCodex() (string, error) {
	if configured := os.Getenv("CROSS_PING_CODEX_BIN"); configured != "" {
		return configured, nil
	}
	shims := ""
	if home, err := os.UserHomeDir(); err == nil {
		shims = filepath.Join(home, ".cc-pets", "shims")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || (shims != "" && filepath.Clean(dir) == filepath.Clean(shims)) {
			continue
		}
		if candidate := CodexInDir(dir); candidate != "" {
			return candidate, nil
		}
	}
	if provider, pid, ok := FindHost(os.Getppid()); ok && provider == ProviderCodex {
		if argv, ok := Arguments(pid); ok && filepath.IsAbs(argv[0]) {
			return argv[0], nil
		}
	}
	return "", ErrCodexNotFound
}

// hostStartTolerance is how far a host's start time may differ from the recorded one.
const hostStartTolerance = 2000

// FindCodexFor is FindCodex for a delivery to a Codex session whose host was recorded: when
// FindCodex finds nothing, it falls back to the executable of that host, while hostPID is alive,
// still matches codex and started within 2 s of hostStartedAt. This reaches the codex of a desktop
// app, which is neither on PATH nor an ancestor of the Slack adapter.
func FindCodexFor(hostPID int, hostStartedAt int64) (string, error) {
	if exe, err := FindCodex(); err == nil {
		return exe, nil
	}
	if exe, ok := hostCodex(hostPID, hostStartedAt); ok {
		return exe, nil
	}
	return "", ErrCodexNotFound
}

// hostCodex returns the executable of a verified codex host: the path the operating system reports,
// else its absolute argv[0].
func hostCodex(pid int, startedAt int64) (string, bool) {
	if pid <= 1 || startedAt <= 0 || !Alive(pid) {
		return "", false
	}
	started, ok := StartTime(pid)
	if !ok || started-startedAt > hostStartTolerance || startedAt-started > hostStartTolerance {
		return "", false
	}
	argv, ok := Arguments(pid)
	if !ok || !MatchesProvider(ProviderCodex, argv) {
		return "", false
	}
	if path, ok := executablePath(pid); ok {
		return path, true
	}
	if filepath.IsAbs(argv[0]) {
		return argv[0], true
	}
	return "", false
}
