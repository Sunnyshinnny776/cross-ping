// Package directory reads and displays the current remote directories (Slack and Feishu) for CLI
// and MCP listings, and routes thread replies to the channel that owns the thread.
package directory

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
)

// Entry is one remote recipient. A Slack entry is current and carries its Status. A Feishu entry
// is a session its device last announced: LastHeard, in Unix milliseconds, is when that device
// last sent anything, and does not say the session is online now. It is 0 for Slack.
type Entry struct {
	Party     core.Party
	Status    string
	LastHeard int64
}

// quietAfter is how long after a device was last heard a send through Feishu mentions it.
const quietAfter = 15 * time.Minute

// The channel directories and thread resolvers; tests replace them.
var (
	slackThread  = slack.ResolveThread
	feishuThread = feishu.ResolveThread

	slackDirectory = func(home, state string, now int64) ([]Entry, error) {
		entries, err := slack.Directory(home, state, now)
		out := make([]Entry, 0, len(entries))
		for _, e := range entries {
			out = append(out, Entry{Party: e.Party, Status: e.Status})
		}
		return out, err
	}
	feishuDirectory = func(home, state string, _ int64) ([]Entry, error) {
		entries, err := feishu.Directory(home, state)
		out := make([]Entry, 0, len(entries))
		for _, e := range entries {
			out = append(out, Entry{Party: e.Party, LastHeard: e.LastHeard})
		}
		return out, err
	}
)

// Current merges the Slack and Feishu directories. A channel that cannot be read does not hide
// the other's entries: they are returned together with the error naming that channel.
func Current() ([]Entry, error) {
	home, err := paths.Home()
	if err != nil {
		return nil, err
	}
	state, err := paths.StateDir()
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	var entries []Entry
	var errs []error
	for _, channel := range []struct {
		name string
		read func(home, state string, now int64) ([]Entry, error)
	}{{"Slack", slackDirectory}, {"Feishu", feishuDirectory}} {
		found, err := channel.read(home, state, now)
		entries = append(entries, found...)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s directory unavailable: %w", channel.name, err))
		}
	}
	return entries, errors.Join(errs...)
}

// ForTarget supplies remote candidates only for a qualified top-level
// address. The thread resolver checks ownership separately. A directory error
// is reported only when no readable entry is on the address's host, so that one
// channel's failure does not block sends through the other.
func ForTarget(address string, read func() ([]Entry, error)) ([]Entry, error) {
	if !strings.Contains(address, "/") || strings.Contains(address, "#") {
		return nil, nil
	}
	entries, err := read()
	host, _, _ := strings.Cut(strings.TrimSpace(address), "/")
	onHost := false
	for _, entry := range entries {
		onHost = onHost || entry.Party.Host == host
	}
	if err != nil && !onHost {
		return nil, err
	}
	return entries, nil
}

// Parties lists the recipients of entries.
func Parties(entries []Entry) []core.Party {
	parties := make([]core.Party, 0, len(entries))
	for _, entry := range entries {
		parties = append(parties, entry.Party)
	}
	return parties
}

// HeardNote is the sentence a send result adds when the recipient's device was last heard more
// than quietAfter ago, with a leading space, or "". A thread reply has no directory entry.
func HeardNote(entries []Entry, to core.Party, now time.Time) string {
	for _, entry := range entries {
		if entry.Party == to && entry.LastHeard > 0 && now.Sub(time.UnixMilli(entry.LastHeard)) > quietAfter {
			return " " + to.Host + " was " + lastHeard(entry.LastHeard, now) + "."
		}
	}
	return ""
}

// lastHeard words how long ago ms was, in whole minutes, hours or days. A time ahead of now
// counts as just now.
func lastHeard(ms int64, now time.Time) string {
	ago := now.Sub(time.UnixMilli(ms))
	switch {
	case ago < time.Minute:
		return "last heard just now"
	case ago < time.Hour:
		return fmt.Sprintf("last heard %dm ago", ago/time.Minute)
	case ago < 24*time.Hour:
		return fmt.Sprintf("last heard %dh ago", ago/time.Hour)
	}
	return fmt.Sprintf("last heard %dd ago", ago/(24*time.Hour))
}

// ResolveThread resolves a thread reply through the channel that owns the thread: Feishu message
// IDs start with "om_", every other thread is a Slack thread_ts.
func ResolveThread(ownerID, base, parent string) (core.Party, error) {
	if strings.HasPrefix(parent, "om_") {
		return feishuThread(ownerID, base, parent)
	}
	return slackThread(ownerID, base, parent)
}

func Row(entry Entry) string {
	p := entry.Party
	fields := []string{core.Address(p)}
	if p.Provider != "" {
		fields = append(fields, p.Provider)
	}
	if entry.Status != "" {
		fields = append(fields, entry.Status)
	}
	if entry.LastHeard > 0 {
		fields = append(fields, lastHeard(entry.LastHeard, time.Now()))
	}
	fields = append(fields, "Remote", "Notice label: "+core.NoticeLabel(p))
	return strings.Join(fields, " · ")
}
