// Package cli dispatches the native executable's public and provider entries.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/cli/directory"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu"
	"github.com/Sunnyshinnny776/cross-ping/internal/hook"
	"github.com/Sunnyshinnny776/cross-ping/internal/mcp"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/update"
)

var sendUsage = func() string {
	flags := "send [--from <local-session>] [--summary <text>]"
	if attach.Supported {
		return flags + " [--attach <path> ...] <to> [message...]"
	}
	return flags + " <to> <message...>"
}()

var usage = `Usage: crossping <command> (also: cross-ping <command>)

  enable [--approve <tools>] [--codex-approve <tools>] [--wake=on|off] [--edit-guard=on|off] [--home <provider>:<path> [--home-name <account>]]  Install Claude, Codex and agy hooks and MCP
  configure [--approve <tools>] [--wake=on|off] [--edit-guard=on|off]        Update wake and edit guard settings
  disable [--home <provider>:<path>]                     Remove integrations and abandon pending messages
  status                                                 Show the local state, sessions and recent receipts
  list                                                   List local sessions and remote (Slack/Feishu) recipients
  ` + sendUsage + `        Send a message to a session or reply in its bound thread
  attachments prune                                      Remove expired private attachment batches
  update [--check]                                       Install a stable archive update or check without changing files
  slack setup                                            Configure Slack interactively in a terminal
  slack <start|stop|status|run>                          Manage the Slack adapter
  feishu setup                                           Configure Feishu interactively in a terminal
  feishu <start|stop|status|run|discover>                Manage the Feishu adapter
  version                                                Show the version
  help                                                   Show this help`

func Run(ctx context.Context, version string, args []string, in io.Reader, out, diagnostics io.Writer) int {
	usageError := func(message string) int { fmt.Fprintln(diagnostics, message); return 2 }
	if len(args) == 0 {
		return usageError(usage)
	}
	cmd, args := args[0], args[1:]
	if !strings.HasPrefix(cmd, "-") || strings.HasPrefix(cmd, "--") {
		cmd = strings.ToLower(cmd)
	}
	var err error
	switch cmd {
	case "version", "-v", "--version":
		_, err = fmt.Fprintln(out, version)
	case "help", "-h", "--help":
		_, err = fmt.Fprintln(out, usage)
	case "update":
		if len(args) > 1 || len(args) == 1 && args[0] != "--check" {
			return usageError("Usage: cross-ping update [--check]")
		}
		err = update.Run(ctx, version, len(args) == 1, out)
	case "enable", "configure", "disable":
		homes, rest, e := setup.ParseHomes(cmd, args)
		if e != nil {
			return usageError(e.Error())
		}
		flags, e := parseSetupFlags(cmd, rest)
		if e != nil {
			return usageError(e.Error())
		}
		err = store.WithLock("lifecycle", func() error {
			if cmd == "configure" && !store.Enabled() {
				return errors.New("Run cross-ping enable first.")
			}
			opts, e := store.MergeOptions(store.CurrentOptions(), flags)
			if e != nil {
				return e
			}
			if cmd == "disable" {
				gateErr := store.SetEnabled(false, opts)
				var stopErr, journalErr, feishuStopErr, feishuJournalErr error
				if gateErr == nil {
					stopErr = slack.Stop(ctx)
					journalErr = slack.CleanupEvents(ctx)
					feishuStopErr = feishu.Stop(ctx)
					feishuJournalErr = feishu.CleanupEvents(ctx)
				}
				setupErr := setup.ApplyLocal(ctx, cmd, opts, homes, out, false)
				inboxErr := store.AbandonAll("cross-ping is off.")
				return errors.Join(gateErr, stopErr, journalErr, feishuStopErr, feishuJournalErr, setupErr, inboxErr)
			}
			_, confirmCodex := flags["codexApprove"]
			return setup.ApplyLocal(ctx, cmd, opts, homes, out, confirmCodex)
		})
		if err == nil {
			if cmd == "configure" {
				opts := store.CurrentOptions()
				_, err = fmt.Fprintf(out, "Options: wake=%t edit-guard=%t\n", opts.Wake, opts.EditGuard)
			} else if cmd == "enable" {
				_, err = fmt.Fprintln(out, "cross-ping is on.")
			} else {
				_, err = fmt.Fprintln(out, "cross-ping is off.")
			}
		}
	case "attachments":
		if len(args) != 1 || !strings.EqualFold(args[0], "prune") {
			return usageError("Usage: crossping attachments prune")
		}
		var result core.MaintenanceResult
		result, err = core.MaintainAttachments(ctx, time.Now().UnixMilli(), "", true)
		if err == nil {
			_, err = fmt.Fprintf(out, "Private attachment usage decreased by %s. Remaining: %s (files: %d).\n",
				core.FormatStorageBytes(result.ReclaimedBytes), core.FormatStorageBytes(result.Usage.Bytes), result.Usage.Files)
		}
	case "slack":
		if len(args) == 1 {
			args = []string{strings.ToLower(args[0])}
		}
		if len(args) == 1 && args[0] == "setup" {
			err = slack.Setup(ctx, in, out)
			break
		}
		return slack.Command(ctx, args, out, diagnostics)
	case "slack-auto":
		if len(args) != 0 {
			return usageError("Usage: cross-ping slack-auto")
		}
		err = slack.RunAuto(ctx)
	case "feishu":
		if len(args) == 1 {
			args = []string{strings.ToLower(args[0])}
		}
		if len(args) == 1 && args[0] == "setup" {
			err = feishu.Setup(ctx, in, out)
			break
		}
		return feishu.Command(ctx, args, out, diagnostics)
	case "feishu-auto":
		if len(args) != 0 {
			return usageError("Usage: cross-ping feishu-auto")
		}
		err = feishu.RunAuto(ctx)
	case "hook":
		if e := hook.Run(args, in, out); e != nil {
			fmt.Fprintln(diagnostics, e)
		}
		return 0
	case "notify-idle":
		if len(args) != 1 || !store.ValidSessionID(args[0]) {
			return usageError("Usage: cross-ping notify-idle <session-id>")
		}
		err = hook.NotifyIdle(args[0])
	case "watch":
		return hook.Watch(ctx, args, in, diagnostics)
	case setup.SidecarCommand:
		if len(args) != 0 {
			return usageError("Usage: cross-ping " + setup.SidecarCommand)
		}
		err = hook.AgyAppSidecar(ctx, diagnostics)
	case "mcp":
		server := mcp.NewLocalServer(version)
		if len(args) != 0 {
			if len(args) != 2 || !strings.EqualFold(args[0], "--provider") || args[1] != "agy" {
				return usageError("Usage: cross-ping mcp [--provider agy]")
			}
			server.Provider = "agy"
		}
		stopMaintenance := core.StartAttachmentMaintenance(ctx, func(err error) {
			fmt.Fprintf(diagnostics, "Attachment maintenance: %v\n", err)
		})
		defer stopMaintenance()
		err = server.Serve(in, out)
	case "status", "list":
		if len(args) != 0 {
			return usageError("Usage: cross-ping " + cmd)
		}
		if cmd == "status" {
			err = printStatus(out)
		} else {
			err = printSessions(out, true)
		}
	case "send":
		send, e := sendArgs(args)
		if e != nil {
			return usageError(e.Error())
		}
		err = sendText(send, out)
	default:
		return usageError(fmt.Sprintf("Unknown command: %s\n\n%s", cmd, usage))
	}
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	return 0
}

func parseSetupFlags(cmd string, args []string) (map[string]string, error) {
	keys := map[string]string{
		"--wake": "wake", "--edit-guard": "editGuard", "--approve": "approve",
		"--claude-allow": "claudeAllow", "--codex-approve": "codexApprove", "--agy-allow": "agyAllow",
	}
	values := make(map[string]string)
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		flag = strings.ToLower(flag)
		key, ok := keys[flag]
		if cmd == "disable" || !ok {
			return nil, fmt.Errorf("Unknown argument: %s", args[0])
		}
		if _, duplicate := values[key]; duplicate {
			return nil, fmt.Errorf("Repeated argument: %s", flag)
		}
		args = args[1:]
		if !inline {
			if len(args) == 0 {
				return nil, fmt.Errorf("%s needs a value", flag)
			}
			value, args = args[0], args[1:]
		}
		values[key] = value
	}
	// Validate usage before taking the lifecycle lock or changing provider files.
	_, err := store.MergeOptions(store.DefaultOptions(), values)
	return values, err
}

type sendArguments struct {
	from, to, body, summary string
	attachments             []string
}

func sendArgs(args []string) (sendArguments, error) {
	var send sendArguments
	for len(args) > 0 {
		word := args[0]
		flag, value, inline := strings.Cut(word, "=")
		flag = strings.ToLower(flag)
		isFrom := flag == "--from" && send.from == ""
		isOption := isFrom || send.to == "" && (flag == "--summary" || flag == "--attach" && attach.Supported)
		if !isOption {
			if send.to != "" {
				break
			}
			if strings.HasPrefix(word, "--") {
				return send, fmt.Errorf("unknown send option: %s", word)
			}
			send.to, args = word, args[1:]
			continue
		}
		args = args[1:]
		if !inline {
			if len(args) == 0 {
				return send, fmt.Errorf("%s needs a value", flag)
			}
			value, args = args[0], args[1:]
		}
		if strings.TrimSpace(value) == "" {
			return send, fmt.Errorf("%s needs a value", flag)
		}
		switch flag {
		case "--from":
			send.from = value
		case "--summary":
			if send.summary != "" {
				return send, errors.New("Repeated argument: --summary")
			}
			var err error
			send.summary, err = core.NormalizeSummary(value)
			if err != nil {
				return send, err
			}
		case "--attach":
			if len(send.attachments) == attach.MaxFiles {
				return send, errors.New("Provide up to eight attachment file paths.")
			}
			send.attachments = append(send.attachments, value)
		}
	}
	if send.to == "" || len(args) == 0 && len(send.attachments) == 0 {
		return send, errors.New("Usage: cross-ping " + sendUsage)
	}
	send.body = strings.Join(args, " ")
	if send.summary == "" {
		summary, ok := core.BodySummary(send.body)
		if !ok {
			return send, errors.New("Provide --summary before the recipient when the message has no short, single-line body.")
		}
		send.summary = summary
	}
	return send, nil
}

func sendText(send sendArguments, out io.Writer) error {
	if !store.Enabled() {
		return errors.New("Run cross-ping enable first.")
	}
	online, err := store.Online()
	if err != nil {
		return err
	}
	var sender core.Party
	if send.from == "" {
		self, e := core.Identify(nil)
		if e != nil {
			return e
		}
		if len(send.attachments) > 0 {
			self, e = core.Identify(&self.Session)
			if e != nil {
				return e
			}
		}
		sender = core.LocalParty(self)
	} else {
		sender, err = core.ResolveTarget(send.from, online, nil)
		if err != nil {
			return err
		}
		if sender.Provider == proc.ProviderChatGPT {
			return errors.New("Send from ChatGPT using its own send_message tool.")
		}
	}
	remote, err := directory.ForTarget(send.to, directory.Current)
	if err != nil {
		return err
	}
	target, err := core.ResolveSendTarget(send.to, sender, online, directory.Parties(remote), directory.ResolveThread)
	if err != nil {
		return err
	}
	notice := fmt.Sprintf("Recipient address: %s\nOutgoing summary for %s: %s", core.Address(target), core.NoticeLabel(target), send.summary)
	receipt, err := core.Send(core.SendRequest{From: sender, To: target, Body: send.body, Summary: send.summary, Attachments: send.attachments, AttachmentSource: core.SourceCWD})
	if err != nil && receipt.ReasonCode != store.ReasonAttachmentRejected {
		return fmt.Errorf("%w\n%s", err, notice)
	}
	status := ""
	for _, s := range online {
		if s.Session == target.Session {
			status = s.Status
			break
		}
	}
	result := core.Summary(receipt, target, status)
	if receipt.Status != store.Undeliverable {
		result += directory.HeardNote(remote, target, time.Now())
	}
	text := fmt.Sprintf("%s\n%s\nMessage id: %s", notice, result, receipt.ID)
	if receipt.Status == store.Undeliverable {
		return errors.New(text)
	}
	_, err = fmt.Fprintln(out, text)
	return err
}
