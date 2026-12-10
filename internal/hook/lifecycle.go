// Package hook handles the synchronous lifecycle events registered with a provider.
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu"
	"github.com/Sunnyshinnny776/cross-ping/internal/hook/codexwake"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Run returns diagnostics to the CLI; the host hook itself is nonblocking.
func Run(args []string, input io.Reader, output io.Writer) error {
	if len(args) < 6 || !strings.EqualFold(args[0], "--provider") || !strings.EqualFold(args[2], "--managed-by") || args[3] != "cross-ping" || !strings.EqualFold(args[4], "--agent-home") || !filepath.IsAbs(args[5]) || !store.Enabled() {
		return nil
	}
	switch args[1] {
	case "agy":
		if len(args) != 8 || args[6] != "--event" {
			return nil
		}
	case "claude", "codex":
		if len(args) != 6 {
			return nil
		}
	default:
		return nil
	}
	provider, pid, ok := proc.FindHost(os.Getppid())
	if !ok || provider != args[1] {
		return nil
	}
	h, ok, err := setup.RegisteredHome(provider, args[5])
	if err != nil || !ok {
		return err
	}
	if provider == "agy" {
		return agyHook(args[7], h, pid, input, output, scheduleIdle)
	}
	var p struct {
		Event      string          `json:"hook_event_name"`
		ID         string          `json:"session_id"`
		Cwd        string          `json:"cwd"`
		Transcript json.RawMessage `json:"transcript_path"`
		Prompt     any             `json:"prompt"`
		ToolInput  any             `json:"tool_input"`
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &p) != nil || !store.ValidSessionID(p.ID) {
		return nil
	}
	status := store.StatusIdle
	switch p.Event {
	case "UserPromptSubmit":
		status = store.StatusBusy
	case "SessionStart", "Stop", "SessionEnd", "PreToolUse":
	default:
		return nil
	}
	known, exists := store.Read(p.ID)
	sameHost := exists && known.Provider == provider && known.HostPID == pid && known.Home == h.Path
	if p.Event == "PreToolUse" {
		if exists && !sameHost || !store.CurrentOptions().EditGuard {
			return nil
		}
		cwd := p.Cwd
		if cwd == "" {
			cwd = known.Cwd
		}
		return guardEdit(output, provider, p.ID, cwd, core.EditedFiles(p.ToolInput))
	}
	if p.Event == "SessionEnd" {
		if !sameHost {
			return nil
		}
		return store.EndSession(p.ID)
	}
	if p.Event == "Stop" && !sameHost {
		return nil
	}
	if exists && store.Live(known) && (known.Provider != provider || p.Event != "SessionStart" && !sameHost) {
		return nil
	}
	if provider == "codex" && string(p.Transcript) == "null" {
		return nil
	}
	self, err := store.Upsert(store.Registration{ID: p.ID, Provider: provider, HostPID: pid, Tty: proc.Tty(pid), Cwd: p.Cwd, Home: h.Path, Account: h.Name, Status: status, PreferredName: os.Getenv("CROSS_PING_NAME")})
	if err != nil {
		return err
	}
	if p.Event == "Stop" {
		return scheduleIdle(p.ID)
	}
	first := p.Event == "SessionStart" || !exists
	text := identityContext(self, first)
	if first {
		// The full notice guidance comes with the full identity, at every SessionStart source
		// (startup, resume, clear, compact) or at a first registration outside SessionStart;
		// deliveries afterwards carry only core.NoticeReminder.
		text += "\n\n" + core.UserUpdateGuidance
	}
	var claim *store.Claim
	if p.Event == "SessionStart" {
		afterSessionStart()
	} else {
		var messages []store.Message
		prompt, _ := p.Prompt.(string)
		var guidance string
		if provider == "codex" {
			claim, messages, guidance, err = codexwake.Claim(p.ID, prompt)
		} else {
			claim, messages, err = store.ClaimInbox(p.ID)
		}
		if err != nil {
			return err
		}
		if claim != nil && !time.Now().Before(outputDeadline(pid, h, p.Event)) {
			// Too late for the host to accept the response: leave the messages pending for the
			// next prompt or check_inbox instead of confirming a delivery the model never sees.
			claim.Abort()
			claim, messages, guidance = nil, nil, ""
		}
		parts := []string{text}
		if len(messages) > 0 && !first {
			parts = append(parts, core.NoticeReminder)
		}
		if guidance != "" {
			parts = append(parts, guidance)
		}
		for _, m := range messages {
			parts = append(parts, core.FormatEnvelope(m))
		}
		text = strings.Join(parts, "\n\n")
	}
	if err := writeContext(output, p.Event, text); err != nil {
		claim.Abort()
		return err
	}
	return claim.Confirm(store.TransportPromptInject)
}

// Called after registering a verified SessionStart. The detached Slack check
// owns its configuration and connection, independent of hook output.
func afterSessionStart() {
	_ = store.Sweep()
	_ = core.MaintainAttachmentsOnStart(time.Now().UnixMilli())
	slack.AutoStart()
	feishu.AutoStart()
}

func identityContext(self store.Session, includeAddress bool) string {
	text := fmt.Sprintf("[cross-ping identity] Your current session_id is %s. Pass this exact value as session_id on every cross-ping tool call. Use the ID supplied by this host for your own session.", self.Session)
	if includeAddress {
		text += fmt.Sprintf(" Your notice label is %s. Your reply address is %s.", core.NoticeLabel(core.LocalParty(self)), self.Address())
	}
	return text
}

// The provider's edit matcher selects these calls. A transient Codex thread can
// edit without a transcript or registration, so only its payload supplies cwd.
func guardEdit(output io.Writer, provider, id, cwd string, files []string) error {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	hits, err := core.GuardHits(id, cwd, files)
	if err != nil || len(hits) == 0 {
		return err
	}
	lines := []string{"Edit paused once. Another session has reserved the following paths:"}
	now := time.Now().UnixMilli()
	for _, hit := range hits {
		lines = append(lines, "- "+hit.Pattern+": "+core.Describe(hit.Other, hit.Holder, now))
	}
	lines = append(lines, "Coordinate with the holder via send_message. If the user explicitly requested this edit, retry it and tell the user which session reserved the path and why.")
	reason := strings.Join(lines, "\n")
	var response any
	if provider == "agy" {
		response = map[string]string{"decision": "deny", "reason": reason}
	} else {
		response = map[string]any{"hookSpecificOutput": map[string]string{
			"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason,
		}}
	}
	body, err := json.Marshal(response)
	if err != nil {
		return err
	}
	return writeAndFlush(output, append(body, '\n'))
}

// A buffered output can accept the response before its downstream stream has.
func writeContext(output io.Writer, event, text string) error {
	response, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text}})
	if err != nil {
		return err
	}
	return writeAndFlush(output, append(response, '\n'))
}

func writeAndFlush(output io.Writer, response []byte) error {
	n, err := output.Write(response)
	if err != nil {
		return err
	}
	if n != len(response) {
		return io.ErrShortWrite
	}
	if flush, ok := output.(interface{ Flush() error }); ok {
		return flush.Flush()
	}
	return nil
}
