package slack

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
)

type DirectoryEntry struct {
	Party     core.Party `json:"party"`
	Status    string     `json:"status,omitempty"`
	ExpiresAt int64      `json:"expiresAt,omitempty"`
}

type directorySnapshot struct {
	Instance    string           `json:"instance"`
	Connection  string           `json:"connection"`
	GeneratedAt int64            `json:"generatedAt"`
	Recipients  []DirectoryEntry `json:"recipients"`
}

func digest(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func entryFor(key, host string, a Advertisement, expiry int64) DirectoryEntry {
	return DirectoryEntry{Party: core.Party{Remote: true, PeerKey: key, Host: host, Name: a.Name,
		Provider: a.Provider, NoticeName: a.NoticeName, RemoteID: a.ID, Ref: digest(key + "/" + a.ID)[:6], AcceptsAttachments: a.Attachments}, Status: a.Status, ExpiresAt: expiry}
}

func botEntry(key, name string) DirectoryEntry {
	return DirectoryEntry{Party: core.Party{Remote: true, PeerKey: key, Name: name, Ref: digest(key)[:6], AcceptsAttachments: true}}
}

func (e DirectoryEntry) valid() bool {
	p := e.Party
	parts := strings.Split(p.PeerKey, "/")
	if len(parts) != 5 || !p.Remote || p.Thread != "" || p.Session != "" || p.System || !sessionName.MatchString(p.Name) {
		return false
	}
	if _, err := PeerKey(parts[0], parts[1], parts[2], parts[3], parts[4]); err != nil {
		return false
	}
	if p.RemoteID == "" {
		return e == botEntry(p.PeerKey, p.Name)
	}
	a := Advertisement{ID: p.RemoteID, Name: p.Name, Provider: p.Provider, Status: e.Status, Attachments: p.AcceptsAttachments, NoticeName: p.NoticeName}
	return hostName.MatchString(p.Host) && a.valid() && e.ExpiresAt > 0 && e == entryFor(p.PeerKey, p.Host, a, e.ExpiresAt)
}

// Directory reads one generation's list without relying on PID liveness. now is Unix milliseconds.
func Directory(home, state string, now int64) ([]DirectoryEntry, error) {
	l := layout{home, state, filepath.Join(home, "var", "slack")}
	if _, err := os.Stat(l.dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	actual, err := filepath.EvalSymlinks(state)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result []DirectoryEntry
	err = l.guard(context.Background(), func() error {
		status, e := l.readStatus()
		if errors.Is(e, os.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		if !status.OwnsState || status.Phase != "connected" || status.StateDir != actual || !instanceID.MatchString(status.Connection) {
			return nil
		}
		var snap directorySnapshot
		if e = readJSON(filepath.Join(l.dir, "directory.json"), &snap); errors.Is(e, os.ErrNotExist) {
			return nil
		} else if e != nil {
			return e
		}
		if snap.Instance != status.Instance || snap.Connection != status.Connection {
			return nil
		}
		if snap.GeneratedAt <= 0 || snap.Recipients == nil {
			return errors.New("Invalid Slack recipient directory.")
		}
		for _, entry := range snap.Recipients {
			if !entry.valid() {
				return errors.New("Invalid Slack directory entry.")
			}
			if entry.ExpiresAt == 0 || entry.ExpiresAt > now {
				result = append(result, entry)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

type peerRoster struct {
	explicit bool
	peer     Peer
	sessions []Advertisement
	at       string
	expires  int64
	instance string
}

func snapshotEntries(peers map[string]peerRoster, now time.Time) []DirectoryEntry {
	entries := []DirectoryEntry{}
	for key, r := range peers {
		if !r.peer.Bridge {
			entries = append(entries, botEntry(key, r.peer.Name))
			continue
		}
		if r.expires <= now.UnixMilli() {
			continue
		}
		for _, a := range r.sessions {
			entries = append(entries, entryFor(key, r.peer.Name, a, r.expires))
		}
	}
	slices.SortFunc(entries, func(a, b DirectoryEntry) int {
		if n := strings.Compare(a.Party.PeerKey, b.Party.PeerKey); n != 0 {
			return n
		}
		return strings.Compare(a.Party.RemoteID, b.Party.RemoteID)
	})
	return entries
}
