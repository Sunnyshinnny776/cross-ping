package cli

import (
	"fmt"
	"io"
	"sort"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/cli/directory"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func printSessions(out io.Writer, includeRemote bool) error {
	online, err := store.Online()
	if err != nil {
		return err
	}
	for _, s := range online {
		tty := s.Tty
		if tty == "" {
			tty = "-"
		}
		if _, err = fmt.Fprintf(out, "%s  %s  %s  pid=%d  %s  %s  pending=%d  Local  notice=%s\n", s.Address(), s.Provider, s.Status, s.HostPID, tty, s.Cwd, store.PendingCount(s.Session), core.NoticeLabel(core.LocalParty(s))); err != nil {
			return err
		}
	}
	if includeRemote {
		remote, err := directory.Current()
		for _, entry := range remote {
			if _, err := fmt.Fprintln(out, directory.Row(entry)); err != nil {
				return err
			}
		}
		if err != nil {
			return err // names the channel; the other channel's entries are listed above
		}
		if len(remote) > 0 {
			return nil
		}
	}
	if len(online) == 0 {
		_, err = fmt.Fprintln(out, "No sessions online.")
		return err
	}
	return nil
}

func printStatus(out io.Writer) error {
	dir, err := paths.StateDir()
	if err != nil {
		return err
	}
	state := "Disabled"
	if store.Enabled() {
		state = "Enabled"
	}
	if _, err = fmt.Fprintf(out, "cross-ping: %s\nState directory: %s\n", state, dir); err != nil {
		return err
	}
	if usage, usageErr := attach.StorageUsage(); usageErr != nil {
		if _, err = fmt.Fprintf(out, "Private attachment usage unavailable: %v\n", usageErr); err != nil {
			return err
		}
	} else if _, err = fmt.Fprintf(out, "Private attachments: %s (files: %d)\n", core.FormatStorageBytes(usage.Bytes), usage.Files); err != nil {
		return err
	}
	if state == "Enabled" {
		opts := store.CurrentOptions()
		if _, err = fmt.Fprintf(out, "Options: wake=%t edit-guard=%t claude-allow=%v codex-approve=%v\n", opts.Wake, opts.EditGuard, opts.ClaudeAllow, opts.CodexApprove); err != nil {
			return err
		}
		missing, err := setup.MissingHookBinaries()
		if err != nil {
			return err
		}
		for _, path := range missing {
			if _, err = fmt.Fprintf(out, "Missing hook executable %s. Rerun cross-ping enable.\n", path); err != nil {
				return err
			}
		}
	}
	if err = printSessions(out, false); err != nil {
		return err
	}
	receipts := store.ListReceipts()
	sort.SliceStable(receipts, func(i, j int) bool { return receipts[i].CreatedAt > receipts[j].CreatedAt })
	if len(receipts) > 0 {
		if _, err = fmt.Fprintln(out, "Recent messages:"); err != nil {
			return err
		}
	}
	for _, r := range receipts[:min(5, len(receipts))] {
		state := r.Status
		if r.Reason != "" {
			state += " (" + r.Reason + ")"
		}
		if _, err = fmt.Fprintf(out, "%s  %s -> %s  %s\n", r.ID, core.Address(r.From), core.Address(r.To), state); err != nil {
			return err
		}
	}
	return nil
}
