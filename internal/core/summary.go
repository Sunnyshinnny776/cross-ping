package core

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// summaryLimit is the longest summary, in characters.
const summaryLimit = 80

var errSummary = errors.New("The summary must be one line of at most 80 characters, without control or text-direction characters.")

// NormalizeSummary checks the one-line summary a sender writes and returns it without surrounding
// white space; "" means no summary. It is always shown after a fixed prefix, so only what can break
// the line or the display is refused: control characters, line and paragraph separators and
// text-direction controls.
func NormalizeSummary(summary string) (string, error) {
	s := strings.TrimSpace(summary)
	if s == "" {
		return "", nil
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > summaryLimit {
		return "", errSummary
	}
	for _, r := range s {
		if unicode.In(r, unicode.Cc, unicode.Zl, unicode.Zp) || directionControl(r) {
			return "", errSummary
		}
	}
	return s, nil
}

// directionControl reports the Unicode bidirectional formatting characters.
func directionControl(r rune) bool {
	return r == '؜' || r == '‎' || r == '‏' ||
		('‪' <= r && r <= '‮') || ('⁦' <= r && r <= '⁩')
}

// BodySummary returns body as its own summary when the whole of it can be shown as one, for callers
// whose sender gave none; ok is false for an empty, long or multi-line body, which needs an
// explicit summary. It never shortens the body.
func BodySummary(body string) (summary string, ok bool) {
	summary, err := NormalizeSummary(body)
	return summary, err == nil && summary != ""
}

// CodexWakeLabel starts the wake prompt of a message with a summary.
const CodexWakeLabel = "Cross Ping 接收提醒"

// CodexWakeText is the prompt `codex queue` submits for m: one line with CodexWakeLabel, the
// sender's notice label and the summary, or the legacy CodexWakePrompt for a message without one. It
// never carries the body, the message ID or the envelope, which reach Codex through its inbox.
func CodexWakeText(m Message) string {
	if IsStorageNotice(m) {
		return StorageNoticeLabel + " · " + StorageNoticeText(m.StorageNotice.UsedBytes, m.StorageNotice.FileCount)
	}
	if m.Summary == "" {
		return CodexWakePrompt
	}
	return CodexWakeLabel + " · " + NoticeLabel(m.From) + ": " + m.Summary
}

// IsCodexWakePrompt reports whether prompt has the form of a wake prompt. Only
// store.ClaimCodexWakeTurn decides whether it is the session's actual wake turn.
func IsCodexWakePrompt(prompt string) bool {
	p := strings.TrimSpace(prompt)
	return p == CodexWakePrompt || !strings.ContainsAny(p, "\r\n") &&
		(strings.HasPrefix(p, CodexWakeLabel+" · ") || strings.HasPrefix(p, StorageNoticeLabel+" · "))
}

// WakeShown reports, for each claimed message, whether a wake prompt already showed its summary to
// Codex: the message submitted the wake that turn verified, or its receipt records that `codex
// queue` accepted its wake. Anything unproven — a shared, failed or timed-out wake, a legacy
// prompt, a prompt that was not verified — is not shown, so its envelope is reported.
func WakeShown(messages []Message, turn store.WakeTurn) []bool {
	shown := make([]bool, len(messages))
	for i, m := range messages {
		if m.Summary == "" {
			continue
		}
		if turn.Verified && turn.MessageID == m.ID {
			shown[i] = true
			continue
		}
		if r, ok, err := store.ReadReceipt(m.ID); err == nil && ok && r.WakeRequested {
			shown[i] = true
		}
	}
	return shown
}
