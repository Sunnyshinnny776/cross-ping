package mcp

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/cli/directory"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

type InboxClaim interface {
	Confirm(transport string) error
	Abort()
}

// Backend is supplied at server startup. Identity and directory calls run for
// each request; a single MCP process may serve several conversations.
type Backend interface {
	LocalBackend
	RemoteRecipients() ([]core.Party, error)
}

func (s Server) call(name string, a, meta map[string]any) (string, InboxClaim, error) {
	b := s.Backend
	if !b.Enabled() {
		return "", nil, errors.New("Run cross-ping enable first.")
	}
	var id *string
	if v, ok := a["session_id"].(string); ok {
		id = &v
	}
	root, hasRoot := meta["antigravity.google/root_conversation_id"]
	if s.Provider == "agy" || hasRoot {
		host := b.HostProvider()
		if s.Provider == "agy" && host != "agy" {
			return "", nil, errors.New("cross-ping is unavailable for this Antigravity host")
		}
		if host == "agy" && hasRoot {
			v, ok := root.(string)
			if !ok || !store.ValidSessionID(v) || id != nil && *id != v {
				return "", nil, errors.New("invalid or conflicting Antigravity conversation ID")
			}
			id = &v
		}
	}
	if id != nil && !store.ValidSessionID(*id) {
		return "", nil, errors.New("invalid session_id; use the ID from this host")
	}
	if name == "save_attachments" {
		if id == nil {
			return "", nil, errors.New("provide the current session_id from the host hook")
		}
		paths, err := b.SaveAttachments(*id, a["message_id"].(string))
		if err != nil {
			return "", nil, err
		}
		return "Workspace copies:\n" + strings.Join(paths, "\n"), nil, nil
	}
	self, err := b.Identify(id)
	if err != nil {
		if id != nil || name != "list_agents" || !errors.Is(err, core.ErrNoIdentity) {
			return "", nil, err
		}
		self = store.Session{}
	}
	if self.Session == "" && (id != nil || name != "list_agents") {
		return "", nil, errors.New("provide the current session_id from the host hook")
	}
	// Text pickup can use a session environment hint when host probing is
	// unavailable. File access also requires proof of the host that owns it.
	files, _ := a["attachments"].([]any)
	if id == nil && (name == "share_files" || name == "send_message" && len(files) > 0) {
		self, err = b.Identify(&self.Session)
		if err != nil {
			return "", nil, err
		}
	}
	switch name {
	case "list_agents":
		text, err := s.directory(self)
		return text, nil, err
	case "send_message", "share_files":
		text, err := s.send(name, self, a)
		return text, nil, err
	case "set_name":
		n := a["name"].(string)
		old, err := b.Rename(self.Session, n)
		return fmt.Sprintf("Renamed %s to %s [%s].", old, n, self.Ref), nil, err
	case "reserve_files":
		r, err := b.Reserve(self, a["paths"], a["reason"], a["ttl_minutes"])
		if err != nil {
			return "", nil, err
		}
		lines := []string{fmt.Sprintf("Reserved %d paths in %s (%g min): %s", len(r.Patterns), r.Root, r.TTLMinutes, strings.Join(r.Patterns, ", "))}
		now := time.Now().UnixMilli()
		for _, c := range r.Conflicts {
			lines = append(lines, "Overlap: "+c.Pattern+" — "+b.Describe(c.Other, c.Holder, now))
		}
		return strings.Join(lines, "\n"), nil, nil
	case "release_files":
		_, released, err := b.Release(self, a["paths"])
		if err != nil && len(released) > 0 {
			return "", nil, fmt.Errorf("Released %s before the error: %w", strings.Join(released, ", "), err)
		}
		if len(released) == 0 {
			return "Nothing to release.", nil, err
		}
		return fmt.Sprintf("Released %d reservations: %s", len(released), strings.Join(released, ", ")), nil, err
	case "list_reservations":
		path, _ := a["path"].(string)
		text, err := reservations(b, self, path)
		return text, nil, err
	case "check_inbox":
		wakePrompt, _ := a["wake_prompt"].(bool)
		if wakePrompt && self.Provider != "codex" {
			return "", nil, errors.New("wake_prompt applies only to Codex wake requests.")
		}
		wakeText, supplied := a["wake_text"].(string)
		if supplied && !wakePrompt {
			return "", nil, errors.New("wake_text requires wake_prompt=true.")
		}
		if wakePrompt && !supplied {
			wakeText = core.CodexWakePrompt
		}
		claim, messages, guidance, err := b.ClaimInbox(self, wakeText)
		if err != nil {
			if claim != nil {
				claim.Abort()
			}
			return "", nil, err
		}
		if len(messages) == 0 {
			if guidance != "" {
				return guidance, claim, nil
			}
			return "No new messages in the inbox.", claim, nil
		}
		var lines []string
		// Preserve an unconfirmed claim if formatting fails before dispatch can return it.
		ready := false
		defer func() {
			if !ready && claim != nil {
				claim.Abort()
			}
		}()
		if guidance != "" {
			lines = append(lines, guidance)
		}
		for _, msg := range messages {
			lines = append(lines, b.FormatEnvelope(msg))
		}
		ready = true
		return strings.Join(lines, "\n\n"), claim, nil
	}
	return "", nil, errors.New("unknown tool")
}

func (s Server) directory(self store.Session) (string, error) {
	locals, err := s.Backend.Online()
	if err != nil {
		return "", err
	}
	count := map[string]int{}
	reserved, err := s.Backend.Active("")
	if err != nil {
		return "", err
	}
	for _, r := range reserved {
		count[r.Session]++
	}
	header := "Current session identity is unavailable or ambiguous."
	if self.Session != "" {
		header = fmt.Sprintf("This session is %s. Notice label: %s.", self.Address(), core.NoticeLabel(core.LocalParty(self)))
	}
	lines := []string{header}
	for _, l := range locals {
		if l.Session == self.Session {
			continue
		}
		tty := l.Tty
		if tty == "" {
			tty = "-"
		}
		age := time.Since(time.UnixMilli(l.StartedAt)).Round(time.Minute)
		line := fmt.Sprintf("%s [%s] · %s · %s · %s · started %s ago · %s · Local", l.Name, l.Ref, l.Provider, l.Status, tty, age, l.Cwd)
		if count[l.Session] > 0 {
			line += fmt.Sprintf(" · %d reserved", count[l.Session])
		}
		lines = append(lines, line+" · Notice label: "+core.NoticeLabel(core.LocalParty(l)))
	}
	if s.chat != nil {
		if store.PendingCount(self.Session) > 0 {
			lines = append(lines, "Pending mail. Use check_inbox to collect it.")
		}
		return strings.Join(lines, "\n"), nil
	}
	remote, err := s.Backend.RemoteDirectory()
	for _, entry := range remote {
		lines = append(lines, directory.Row(entry))
	}
	if err != nil {
		// Each channel names itself in err; the other channel's entries stay listed.
		return "", fmt.Errorf("%s\n%w", strings.Join(lines, "\n"), err)
	}
	if len(lines) == 1 {
		lines = append(lines, "No other sessions online.")
	}
	return strings.Join(lines, "\n"), nil
}

func (s Server) send(name string, self store.Session, a map[string]any) (string, error) {
	b := s.Backend
	locals, err := b.Online()
	if err != nil {
		return "", err
	}
	address := a["to"].(string)
	var remotes []core.Party
	var entries []directory.Entry
	if full, ok := b.(Backend); ok && !strings.Contains(address, "#") {
		remotes, err = full.RemoteRecipients()
	} else {
		entries, err = directory.ForTarget(address, b.RemoteDirectory)
		remotes = directory.Parties(entries)
	}
	if err != nil {
		return "", err
	}
	sender := core.LocalParty(self)
	to, err := b.ResolveSendTarget(address, sender, locals, remotes)
	if err != nil {
		return "", err
	}
	body, _ := a["message"].(string)
	notify, _ := a["notify_when_idle"].(bool)
	req := core.SendRequest{From: sender, To: to, Body: body, NotifyWhenIdle: notify, AttachmentSource: core.SourceCWD}
	summary, err := core.NormalizeSummary(a["summary"].(string))
	if err != nil {
		return "", err
	}
	if summary == "" {
		return "", fmt.Errorf("%s requires a nonempty summary", name)
	}
	req.Summary = summary
	notice := func(summary string) string {
		return fmt.Sprintf("Recipient address: %s\nOutgoing summary for %s: %s", core.Address(to), core.NoticeLabel(to), summary)
	}
	reject := func(err error) (string, error) {
		if req.Summary == "" {
			return "", err
		}
		return "", fmt.Errorf("%w\n%s", err, notice(req.Summary))
	}
	key := "attachments"
	if name == "share_files" {
		if !to.Remote {
			return "", errors.New("share_files requires a remote recipient")
		}
		key = "paths"
		req.AttachmentSource = core.SourceExternal
	}
	files, _ := a[key].([]any)
	for _, v := range files {
		path := v.(string)
		if name == "share_files" && !filepath.IsAbs(path) {
			return "", errors.New("share_files requires absolute file paths")
		}
		req.Attachments = append(req.Attachments, path)
	}
	if len(files) > 0 && (!to.Remote || !to.AcceptsAttachments) {
		return reject(errors.New("select a remote recipient that accepts attachments"))
	}
	if notify && to.Remote {
		return reject(errors.New("remote recipients do not support idle notifications"))
	}
	r, err := b.Send(req)
	if err != nil && r.ReasonCode != store.ReasonAttachmentRejected {
		return reject(err)
	}
	targetStatus := ""
	for _, local := range locals {
		if local.Session == to.Session {
			targetStatus = local.Status
			break
		}
	}
	text := b.Summary(r, to, targetStatus)
	if r.Summary != "" {
		text = notice(r.Summary) + "\n" + text
	}
	if r.Status != store.Undeliverable {
		text += directory.HeardNote(entries, to, time.Now())
	}
	if notify && r.Status != store.Undeliverable {
		text += " Subscribed to the recipient's next idle notice."
	}
	text += "\nMessage id: " + r.ID
	if self.Provider == "agy" {
		text = agySendResult(r, text)
	}
	if r.Status == store.Undeliverable {
		return "", errors.New(text)
	}
	return text, nil
}

// Keep the reusable notice apart from the routing and receipt details that agy
// also sees. Only a recorded receipt supplies a notice.
func agySendResult(r core.Receipt, details string) string {
	if r.ID == "" || r.Summary == "" {
		return details
	}
	var status string
	switch r.Status {
	case store.Pending:
		switch {
		case !r.To.Remote:
			status = "等待对方查看"
		case r.PostedAt > 0:
			status = "已发布到" + channelName(r) + "，等待远端确认"
		default:
			status = "已在本地排队，等待远端确认"
		}
	case store.Delivered:
		status = "已送达对方会话"
	case store.Accepted:
		status = "远端 cross-ping 已接收"
	case store.Posted:
		status = "已发布到" + channelName(r)
	case store.Unconfirmed:
		status = "投递结果未确认"
	case store.Expired:
		status = "消息已过期"
	case store.Undeliverable:
		status = "未能投递"
	default:
		return details
	}
	return fmt.Sprintf("For this send outcome, copy only the following notice line verbatim into your reply. Keep the full address, ref, message ID and any other receipt details in this tool result.\n> **Cross Ping 发送提醒** · %s: %s · %s\n\nTool details (keep the full address and message ID here):\n%s", core.NoticeLabel(r.To), r.Summary, status, details)
}

func reservations(b LocalBackend, self store.Session, path string) (string, error) {
	root, err := b.RepoRoot(self.Cwd)
	if err != nil {
		return "", err
	}
	active, err := b.Active(root)
	if err != nil {
		return "", err
	}
	filter := ""
	if strings.TrimSpace(path) != "" {
		p, ok := b.NormalizePattern(root, self.Cwd, path)
		if !ok {
			return "", errors.New("path is outside the repository")
		}
		filter = p
	}
	live, err := b.Online()
	if err != nil {
		return "", err
	}
	holders := map[string]store.Session{}
	for _, l := range live {
		holders[l.Session] = l
	}
	var lines []string
	for _, r := range active {
		if filter == "" || b.PatternMatches(r.Pattern, filter) {
			lines = append(lines, b.Describe(r, holders[r.Session], time.Now().UnixMilli()))
		}
	}
	if len(lines) == 0 {
		return "No file reservations in " + root + ".", nil
	}
	return fmt.Sprintf("File reservations in %s (%d):\n%s", root, len(lines), strings.Join(lines, "\n")), nil
}

// channelName names the remote channel a receipt was posted to, for its notice.
func channelName(r core.Receipt) string {
	if r.Transport != nil && r.Transport.Kind == store.TransportFeishuBridge {
		return "飞书"
	}
	return " Slack"
}
