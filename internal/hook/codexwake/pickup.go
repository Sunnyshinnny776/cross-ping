// Package codexwake shares Codex inbox pickup between the prompt hook and MCP.
package codexwake

import (
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Claim returns notice guidance separately from the complete envelopes. The
// caller still has to flush them before confirming the claim.
func Claim(id, prompt string) (*store.Claim, []core.Message, string, error) {
	var claim *store.Claim
	var messages []core.Message
	var turn store.WakeTurn
	var empty bool
	var err error
	if core.IsCodexWakePrompt(prompt) {
		claim, messages, turn, empty, err = store.ClaimCodexWakeTurn(id, prompt)
	} else {
		claim, messages, err = store.ClaimInbox(id)
	}
	if err != nil {
		return claim, messages, "", err
	}
	if empty {
		if strings.TrimSpace(prompt) == core.CodexWakePrompt {
			return claim, messages, core.CodexInboxEmpty + " Without calling check_inbox, reply with exactly this one line:\n> **Cross Ping 接收提醒** · 此提醒已处理，当前无需操作。", nil
		}
		return claim, messages, core.CodexInboxEmpty + " End this wake silently without calling check_inbox.", nil
	}
	var skip, show, coveredStorage, newStorage []string
	shown := core.WakeShown(messages, turn)
	presented := messages
	for i, covered := range shown {
		id := messages[i].ID
		switch {
		case core.IsStorageNotice(messages[i]) && covered:
			if len(coveredStorage) == 0 {
				// Leave the claim's original message slice intact for confirmation.
				presented = make([]store.Message, i, len(messages))
				copy(presented, messages[:i])
			}
			coveredStorage = append(coveredStorage, id)
			// The queue line was the entire notice. The original claim still
			// confirms this ID when the caller flushes its output.
			continue
		case core.IsStorageNotice(messages[i]):
			newStorage = append(newStorage, id)
		case covered:
			skip = append(skip, id)
		default:
			show = append(show, id)
		}
		if len(coveredStorage) != 0 {
			presented = append(presented, messages[i])
		}
	}
	var instructions []string
	if len(skip) > 0 {
		instructions = append(instructions, "Process these envelopes without a second receive notice (covered by Codex queue): "+strings.Join(skip, ", "))
	}
	if len(show) > 0 {
		instructions = append(instructions, "Show one receive notice for each of these envelopes: "+strings.Join(show, ", "))
	}
	if len(coveredStorage) > 0 {
		instructions = append(instructions, "Storage notices already displayed by the Codex wake; do not repeat these IDs: "+strings.Join(coveredStorage, ", "))
	}
	if len(newStorage) > 0 {
		instructions = append(instructions, "Show the storage notice line for each of these IDs: "+strings.Join(newStorage, ", "))
	}
	if len(presented) == 0 && turn.Verified && len(coveredStorage) > 0 {
		instructions = append(instructions, "End this storage wake silently.")
	}
	return claim, presented, strings.Join(instructions, "\n"), nil
}
