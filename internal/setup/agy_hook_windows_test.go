package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Use the existing setup test executable as the child. Set CmdLine verbatim:
// passing the hook as another exec.Command argument would test Go's escaping
// instead of the outer quotes supplied by the native agy runner.
func TestAgyWindowsNativeArgvStdin(t *testing.T) {
	e := testenv.New(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XP_SETUP_ARGV_PROBE", "1")
	t.Setenv("XP_NAME", "MUST_NOT_BE_EXPANDED")
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	const input = "{\"hookEventName\":\"Stop\",\"cwd\":\"工作目录\",\"fullyIdle\":true}\r\n"
	for _, home := range []string{filepath.Join(e.Home, "测试 & QA (two words)"), `D:\`, filepath.Join(e.Home, "用户 %XP_NAME% !XP_NAME! O'Brien & 空格") + `\`} {
		h := hookCommand{Binary: bin, Provider: "agy", Role: "hook", Home: home, Event: "Stop"}
		rendered, err := h.renderWindowsAgy()
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"hook", "--provider", "agy", "--managed-by", "cross-ping", "--agent-home", home, "--event", "Stop"}
		direct := exec.CommandContext(t.Context(), bin, want...)
		direct.Stdin = strings.NewReader(input)
		wantOutput, err := direct.Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, prefix := range []string{"cmd /s /c ", "cmd /v:on /s /c "} {
			cmd := exec.CommandContext(t.Context(), shell)
			cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: prefix + `"` + rendered + `"`}
			cmd.Stdin = strings.NewReader(input)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s: %v: %s", prefix, err, stderr.Bytes())
			}
			var got struct {
				Args  []string
				Input string
			}
			if !bytes.Equal(out, wantOutput) || stderr.Len() != 0 {
				t.Fatalf("changed native output: stdout %q, stderr %q", out, stderr.Bytes())
			}
			if err := json.Unmarshal(out, &got); err != nil || !slices.Equal(got.Args, want) || got.Input != input {
				t.Fatalf("%s: got args %q, stdin %q, decode error %v", prefix, got.Args, got.Input, err)
			}
		}
	}
}

// Compare a real native failure to a direct invocation. reg.exe rejects the
// unknown "hook" operation before performing any registry access.
func TestAgyWindowsChildExitAndStreams(t *testing.T) {
	e := testenv.New(t)
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	h := hookCommand{Binary: filepath.Join(system, "reg.exe"), Home: filepath.Join(e.Home, "含 %PATH% !PATH!"), Provider: "agy", Role: "hook", Event: "Stop"}
	rendered, err := h.renderWindowsAgy()
	if err != nil {
		t.Fatal(err)
	}
	run := func(cmd *exec.Cmd) (int, []byte, []byte) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		var failed *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &failed) {
			t.Fatalf("expected native error, got %v", err)
		}
		return failed.ExitCode(), stdout.Bytes(), stderr.Bytes()
	}
	direct := exec.CommandContext(t.Context(), h.Binary, "hook", "--provider", "agy", "--managed-by", "cross-ping", "--agent-home", h.Home, "--event", h.Event)
	code, stdout, stderr := run(direct)
	wrapped := exec.CommandContext(t.Context(), filepath.Join(system, "cmd.exe"))
	wrapped.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + rendered + `"`}
	gotCode, gotOut, gotErr := run(wrapped)
	if code != gotCode || !bytes.Equal(stdout, gotOut) || !bytes.Equal(stderr, gotErr) {
		t.Fatalf("direct = (%d, %q, %q), via hook = (%d, %q, %q)", code, stdout, stderr, gotCode, gotOut, gotErr)
	}
}
