package hook

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func agyHook(event string, home setup.Home, pid int, input io.Reader, output io.Writer, onIdle func(string) error) error {
	switch event {
	case "SessionStart", "PreInvocation", "Stop", "PreToolUse":
	default:
		return nil
	}
	var p struct {
		ID             string          `json:"conversationId"`
		WorkspacePaths []string        `json:"workspacePaths"`
		Cwd            string          `json:"cwd"`
		FullyIdle      json.RawMessage `json:"fullyIdle"`
		ToolCall       json.RawMessage `json:"toolCall"`
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &p) != nil || !store.ValidSessionID(p.ID) {
		return nil
	}
	if event == "Stop" && string(p.FullyIdle) == "false" {
		return nil
	}
	known, exists := store.Read(p.ID)
	if exists && store.Live(known) && (known.Provider != "agy" || known.HostPID != pid || known.Home != home.Path) {
		return nil
	}
	cwd := p.Cwd
	if len(p.WorkspacePaths) > 0 && p.WorkspacePaths[0] != "" {
		cwd = p.WorkspacePaths[0]
	}
	if !filepath.IsAbs(cwd) {
		cwd = known.Cwd
	}
	if !filepath.IsAbs(cwd) {
		cwd, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	if event == "PreToolUse" {
		if !store.CurrentOptions().EditGuard {
			return nil
		}
		var tool struct {
			Name string
			Args struct{ Path, TargetFile, FilePath string }
		}
		if json.Unmarshal(p.ToolCall, &tool) != nil {
			return nil
		}
		var file string
		switch tool.Name {
		case "edit_file", "write_file":
			file = tool.Args.Path
		case "write_to_file", "replace_file_content", "multi_replace_file_content", "sed_file":
			file = cmp.Or(tool.Args.TargetFile, tool.Args.FilePath, tool.Args.Path)
		}
		if file == "" {
			return nil
		}
		return guardEdit(output, "agy", p.ID, cwd, []string{file})
	}
	status := store.StatusIdle
	if event == "PreInvocation" {
		status = store.StatusBusy
	}
	self, err := store.Upsert(store.Registration{ID: p.ID, Provider: "agy", HostPID: pid, Tty: proc.Tty(pid), Cwd: cwd, Home: home.Path, Account: home.Name, Status: status, PreferredName: os.Getenv("CROSS_PING_NAME")})
	if err != nil {
		return err
	}
	if event == "Stop" {
		return onIdle(p.ID)
	}
	if event == "SessionStart" {
		afterSessionStart()
	}
	var steps []map[string]any
	injectIdentity := event == "SessionStart" || !exists
	if injectIdentity {
		steps = append(steps, map[string]any{"systemMessage": map[string]string{"systemMessage": identityContext(self, true) + "\n\n" + core.UserUpdateGuidance}})
	}
	var claim *store.Claim
	if event == "PreInvocation" && (known.Status != store.StatusBusy || store.CurrentOptions().Wake) {
		var messages []store.Message
		claim, messages, err = store.ClaimInbox(p.ID)
		if err != nil {
			return err
		}
		defer claim.Abort()
		if len(messages) > 0 {
			// The reminder is cross-ping's own text, which the App keeps out of the visible
			// conversation as a system message. Envelopes carry peer text and stay user input.
			if !injectIdentity {
				steps = append(steps, map[string]any{"systemMessage": map[string]string{"systemMessage": core.NoticeReminder}})
			}
			var text []string
			for _, m := range messages {
				text = append(text, core.FormatEnvelope(m))
			}
			steps = append(steps, map[string]any{"userMessage": strings.Join(text, "\n\n")})
		}
	}
	if len(steps) != 0 {
		b, err := json.Marshal(map[string]any{"injectSteps": steps})
		if err != nil {
			return err
		}
		if err = writeAndFlush(output, append(b, '\n')); err != nil {
			return err
		}
	}
	return claim.Confirm(store.TransportAgyHook)
}
