package feishu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// DirectoryEntry is a session its device last announced. LastHeard is when that device last
// sent anything, in Unix milliseconds. Neither says that the session is online now.
type DirectoryEntry struct {
	Party     core.Party `json:"party"`
	LastHeard int64      `json:"lastHeard"`
}

type directorySnapshot struct {
	Instance    string           `json:"instance"`
	Connection  string           `json:"connection"`
	GeneratedAt int64            `json:"generatedAt"`
	Recipients  []DirectoryEntry `json:"recipients"`
}

func entryFor(key, host string, a Advertisement, heard int64) DirectoryEntry {
	return DirectoryEntry{Party: remoteParty(key, host, a), LastHeard: heard}
}

// remoteParty is a peer session as a core party.
func remoteParty(key, host string, a Advertisement) core.Party {
	return core.Party{Remote: true, Channel: store.ChannelFeishu, PeerKey: key, Host: host, Name: a.Name, Provider: a.Provider,
		NoticeName: a.NoticeName, RemoteID: a.ID, Ref: digest(key + "/" + a.ID)[:6], AcceptsAttachments: a.Attachments}
}

func (e DirectoryEntry) valid() bool {
	p := e.Party
	if !p.Remote || p.Thread != "" || p.Session != "" || p.System || !validPeerKey(p.PeerKey) || !hostName.MatchString(p.Host) || e.LastHeard <= 0 {
		return false
	}
	a := Advertisement{ID: p.RemoteID, Name: p.Name, Provider: p.Provider, NoticeName: p.NoticeName, Attachments: p.AcceptsAttachments}
	return a.valid() && e == entryFor(p.PeerKey, p.Host, a, e.LastHeard)
}

// Directory reads the list of the worker that holds the lock now, without relying on its PID.
// Unlike the Slack directory it has no leases.
func Directory(home, state string) ([]DirectoryEntry, error) {
	l := layout{home, state, filepath.Join(home, "var", "feishu")}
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
			return errors.New("Invalid Feishu recipient directory.")
		}
		for _, entry := range snap.Recipients {
			if !entry.valid() {
				return errors.New("Invalid Feishu directory entry.")
			}
			result = append(result, entry)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func snapshotEntries(peers map[string]peerRoster) []DirectoryEntry {
	entries := []DirectoryEntry{}
	for key, r := range peers {
		for _, a := range r.sessions {
			entries = append(entries, entryFor(key, r.peer.Host, a, r.heard))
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
