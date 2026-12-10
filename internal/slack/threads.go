package slack

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const threadLifetime = 48 * time.Hour

var errThreadNotOwned = errors.New("This Slack thread does not belong to the sending session or has expired.")

// The adapter holds the state lock and is the only writer. A Slack timestamp
// identifies a parent within a channel; PeerKey also binds the workspace and bot identities.
type threadBinding struct {
	Owner    string     `json:"owner"`
	Remote   core.Party `json:"remote"`
	Activity int64      `json:"activity"`
	Aliases  []string   `json:"aliases"`
}

type threadPeers map[string]threadBinding

func readThreads(state, parent string) (threadPeers, error) {
	if !slackTS.MatchString(parent) {
		return nil, errThreadNotOwned
	}
	set := threadPeers{}
	err := readJSON(filepath.Join(state, "slack-threads", parent+".json"), &set)
	if errors.Is(err, os.ErrNotExist) {
		return threadPeers{}, nil
	}
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, errors.New("Invalid Slack thread binding.")
	}
	for key, b := range set {
		if !store.ValidSessionID(b.Owner) || !validThreadParty(b.Remote) || b.Remote.Thread != parent || b.Remote.PeerKey != key || b.Activity <= 0 {
			return nil, errors.New("Invalid Slack thread binding.")
		}
	}
	return set, nil
}

func canonicalParty(p core.Party) core.Party {
	if host, name, ok := strings.Cut(p.Name, "/"); ok && p.RemoteID != "" && (p.Host == "" || p.Host == host) {
		p.Host, p.Name = host, name
	}
	return p
}

func validThreadParty(p core.Party) bool {
	if !p.Remote || p.System || p.Session != "" || !slackTS.MatchString(p.Thread) {
		return false
	}
	parts := strings.Split(p.PeerKey, "/")
	if len(parts) != 5 {
		return false
	}
	if _, err := PeerKey(parts[0], parts[1], parts[2], parts[3], parts[4]); err != nil {
		return false
	}
	if p.RemoteID == "" {
		return p.Host == "" && sessionName.MatchString(p.Name) && p.Ref == digest(p.PeerKey)[:6]
	}
	return hostName.MatchString(p.Host) && sessionName.MatchString(strings.TrimPrefix(p.Name, p.Host+"/")) && routingID.MatchString(p.RemoteID) && p.Ref == digest(p.PeerKey + "/" + p.RemoteID)[:6]
}

func baseAddress(p core.Party) string { p.Thread = ""; return core.Address(p) }
func (b threadBinding) active(now time.Time) bool {
	return b.Activity > now.Add(-threadLifetime).UnixMilli()
}
func (b threadBinding) owns(owner, key, remoteID string) bool {
	return b.Owner == owner && b.Remote.PeerKey == key && b.Remote.RemoteID == remoteID
}

// merge adds a proven address to the original pair. A replay can recover an
// earlier alias but cannot move the activity clock forward to its replay time.
func (set threadPeers) merge(owner string, p core.Party, at int64) (bool, error) {
	p = canonicalParty(p)
	if !store.ValidSessionID(owner) || !validThreadParty(p) || at <= 0 {
		return false, errThreadNotOwned
	}
	b, ok := set[p.PeerKey]
	if ok && !b.owns(owner, p.PeerKey, p.RemoteID) {
		return false, errThreadNotOwned
	}
	alias := baseAddress(p)
	changed := false
	if !slices.Contains(b.Aliases, alias) {
		b.Aliases = append(b.Aliases, alias)
		changed = true
	}
	if !ok || at > b.Activity {
		b.Owner, b.Remote, b.Activity = owner, p, at
		changed = true
	}
	set[p.PeerKey] = b
	return changed, nil
}

func rememberThread(state, owner string, p core.Party, at int64) error {
	set, err := readThreads(state, p.Thread)
	if err != nil {
		return err
	}
	changed, err := set.merge(owner, p, at)
	if err != nil || !changed {
		return err
	}
	dir := filepath.Join(state, "slack-threads")
	if err = paths.Prepare(dir); err != nil {
		return err
	}
	return store.WriteJSON(filepath.Join(dir, p.Thread+".json"), set)
}

// receiptThread reconstructs evidence after a process crash. Picking up an inbox or
// receiving an ACK is not thread activity.
func receiptThread(r core.Receipt) (owner string, remote core.Party, at int64) {
	switch {
	case strings.HasPrefix(r.ID, "m") && !r.From.Remote && !r.From.System && r.To.Remote && r.Transport != nil && r.Transport.Thread != "" &&
		(r.Transport.Kind == store.TransportSlackBridge && r.PostedAt > 0 || r.Transport.Kind == store.TransportSlack && r.Status == store.Posted):
		p := r.To
		p.Thread = r.Transport.Thread
		at = r.PostedAt
		if at == 0 {
			at = r.UpdatedAt
		} // a plain bot's posted receipt is terminal
		return r.From.Session, p, at
	case strings.HasPrefix(r.ID, "s") && !r.To.Remote && !r.To.System && r.From.Remote && r.From.Thread != "" && (r.Status == store.Pending || r.Status == store.Delivered):
		return r.To.Session, r.From, r.CreatedAt
	}
	return "", core.Party{}, 0
}

func restoreThreads(state string, now time.Time) error {
	var firstErr error
	for _, r := range store.ListReceipts() {
		owner, p, at := receiptThread(r)
		if at <= now.Add(-threadLifetime).UnixMilli() || !store.ValidSessionID(owner) || !validThreadParty(canonicalParty(p)) {
			continue
		}
		if err := rememberThread(state, owner, p, at); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (set threadPeers) includeReceipts(parent string, now time.Time) error {
	// A fast local wake can precede the adapter's binding write. Read the
	// accepted receipt in that gap; only the adapter ever publishes bindings.
	for _, r := range store.ListReceipts() {
		owner, p, at := receiptThread(r)
		if p.Thread != parent || at <= now.Add(-threadLifetime).UnixMilli() {
			continue
		}
		if _, err := set.merge(owner, p, at); err != nil {
			return err
		}
	}
	return nil
}

// A replayed top-level Slack event cannot recreate a long-expired conversation
// after both the original receipt and its binding have been pruned.
func oldRoot(ts string, now time.Time) bool {
	micros, err := stamp(ts)
	return err != nil || !time.UnixMicro(micros).After(now.Add(-threadLifetime))
}

func lookupOwner(state, key, parent string, now time.Time) (threadBinding, error) {
	set, err := readThreads(state, parent)
	if err != nil {
		return threadBinding{}, err
	}
	if b, ok := set[key]; ok && b.active(now) {
		return b, nil
	}
	if err = set.includeReceipts(parent, now); err != nil {
		return threadBinding{}, err
	}
	if b, ok := set[key]; ok && b.active(now) {
		return b, nil
	}
	return threadBinding{}, errThreadNotOwned
}

// ResolveThread is the read-only callback for core.ResolveSendTarget. base
// includes the displayed ref. A notice label never participates in routing.
func ResolveThread(ownerID, base, parent string) (core.Party, error) {
	state, err := paths.StateDir()
	if err != nil {
		return core.Party{}, err
	}
	if !store.ValidSessionID(ownerID) {
		return core.Party{}, errThreadNotOwned
	}
	local, ok := store.Read(ownerID)
	if !ok || !store.Live(local) {
		return core.Party{}, errThreadNotOwned
	}
	now := time.Now()
	set, err := readThreads(state, parent)
	if err != nil {
		return core.Party{}, err
	}
	if err := set.includeReceipts(parent, now); err != nil {
		return core.Party{}, err
	}
	var result core.Party
	for _, b := range set {
		if b.Owner != ownerID || !b.active(now) || !slices.Contains(b.Aliases, base) {
			continue
		}
		if result.Remote {
			return core.Party{}, errThreadNotOwned
		}
		result = b.Remote
	}
	if result.Remote {
		return result, nil
	}
	// A newly advertised alias is also usable, but only for the bound identity.
	// Fresh directory data can supply a spelling, never ownership.
	if len(set) > 0 {
		home, err := paths.Home()
		if err != nil {
			return core.Party{}, err
		}
		entries, err := Directory(home, state, now.UnixMilli())
		if err != nil {
			return core.Party{}, err
		}
		for _, entry := range entries {
			p := entry.Party
			b, ok := set[p.PeerKey]
			if !ok || !b.active(now) || !b.owns(ownerID, p.PeerKey, p.RemoteID) || baseAddress(p) != base {
				continue
			}
			if result.Remote {
				return core.Party{}, errThreadNotOwned
			}
			result = p
			result.Thread = parent
		}
	}
	if !result.Remote {
		return core.Party{}, errThreadNotOwned
	}
	return result, nil
}

// Before a discovered peer renews its roster, a bound reply can use the
// original endpoint only if the active configuration still trusts it.
func (a *adapter) threadPeer(key string) (Peer, bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 5 || parts[0] != a.identity.TeamID || parts[1] != a.identity.BotID {
		return Peer{}, false
	}
	p, ok := a.peer(messageEvent{Type: "message", Channel: parts[2], BotID: parts[3], User: parts[4]}, false, true)
	return p, ok
}

func pruneThreads(state string, now time.Time) {
	dir := filepath.Join(state, "slack-threads")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		parent, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !f.Type().IsRegular() || !slackTS.MatchString(parent) {
			continue
		}
		set, err := readThreads(state, parent)
		if err != nil {
			continue
		}
		changed := false
		for key, b := range set {
			if !b.active(now) {
				delete(set, key)
				changed = true
			}
		}
		if !changed {
			continue
		}
		path := filepath.Join(dir, f.Name())
		if len(set) == 0 {
			_ = os.Remove(path)
		} else {
			_ = store.WriteJSON(path, set)
		}
	}
}
