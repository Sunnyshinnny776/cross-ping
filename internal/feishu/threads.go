package feishu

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

// transportBridge marks receipts of messages posted to a Feishu peer.
const transportBridge = store.TransportFeishuBridge

var errThreadNotOwned = errors.New("This Feishu thread does not belong to the sending session or has expired.")

// threadBinding ties a conversation, named by its root message, to the local session and the
// remote identity that started it, so that a new session with the same name cannot take it over.
// The adapter holds the state lock and is the only writer.
type threadBinding struct {
	Owner    string     `json:"owner"`
	Remote   core.Party `json:"remote"`
	Activity int64      `json:"activity"`
	Aliases  []string   `json:"aliases"`
}

type threadPeers map[string]threadBinding

func readThreads(state, root string) (threadPeers, error) {
	if !feishuMsgID.MatchString(root) {
		return nil, errThreadNotOwned
	}
	set := threadPeers{}
	err := readJSON(filepath.Join(state, "feishu-threads", root+".json"), &set)
	if errors.Is(err, os.ErrNotExist) {
		return threadPeers{}, nil
	}
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, errors.New("Invalid Feishu thread binding.")
	}
	for key, b := range set {
		if !store.ValidSessionID(b.Owner) || !validThreadParty(b.Remote) || b.Remote.Thread != root || b.Remote.PeerKey != key || b.Activity <= 0 {
			return nil, errors.New("Invalid Feishu thread binding.")
		}
	}
	return set, nil
}

// canonicalParty splits a "host/name" name that an older record may carry.
func canonicalParty(p core.Party) core.Party {
	if host, name, ok := strings.Cut(p.Name, "/"); ok && (p.Host == "" || p.Host == host) {
		p.Host, p.Name = host, name
	}
	return p
}

func validThreadParty(p core.Party) bool {
	return p.Remote && isFeishu(p) && !p.System && p.Session == "" && feishuMsgID.MatchString(p.Thread) && validPeerKey(p.PeerKey) &&
		hostName.MatchString(p.Host) && sessionName.MatchString(p.Name) && routingID.MatchString(p.RemoteID) &&
		p.Ref == digest(p.PeerKey + "/" + p.RemoteID)[:6]
}

func baseAddress(p core.Party) string { p.Thread = ""; return core.Address(p) }
func (b threadBinding) active(now time.Time) bool {
	return b.Activity > now.Add(-threadLifetime).UnixMilli()
}
func (b threadBinding) owns(owner, key, remoteID string) bool {
	return b.Owner == owner && b.Remote.PeerKey == key && b.Remote.RemoteID == remoteID
}

// merge adds a proven address to the original pair. A replay can recover an earlier
// alias but cannot move the activity clock forward to its replay time.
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
	dir := filepath.Join(state, "feishu-threads")
	if err = paths.Prepare(dir); err != nil {
		return err
	}
	return store.WriteJSON(filepath.Join(dir, p.Thread+".json"), set)
}

// receiptThread reconstructs thread evidence across a process crash. Picking up an inbox
// or receiving an ACK is not thread activity.
func receiptThread(r core.Receipt) (owner string, remote core.Party, at int64) {
	switch {
	case strings.HasPrefix(r.ID, "m") && !r.From.Remote && !r.From.System && r.To.Remote && isFeishu(r.To) &&
		r.Transport != nil && r.Transport.Kind == transportBridge && r.Transport.Thread != "" && r.PostedAt > 0:
		p := r.To
		p.Thread = r.Transport.Thread
		return r.From.Session, p, r.PostedAt
	case strings.HasPrefix(r.ID, "s") && !r.To.Remote && !r.To.System && r.From.Remote && isFeishu(r.From) && r.From.Thread != "" &&
		(r.Status == store.Pending || r.Status == store.Delivered):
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

// includeReceipts covers the gap before the adapter writes a binding: a fast local wake
// can reply first. Only the adapter publishes bindings.
func (set threadPeers) includeReceipts(root string, now time.Time) error {
	for _, r := range store.ListReceipts() {
		owner, p, at := receiptThread(r)
		if p.Thread != root || at <= now.Add(-threadLifetime).UnixMilli() {
			continue
		}
		if _, err := set.merge(owner, p, at); err != nil {
			return err
		}
	}
	return nil
}

func lookupOwner(state, key, root string, now time.Time) (threadBinding, error) {
	set, err := readThreads(state, root)
	if err != nil {
		return threadBinding{}, err
	}
	if b, ok := set[key]; ok && b.active(now) {
		return b, nil
	}
	if err = set.includeReceipts(root, now); err != nil {
		return threadBinding{}, err
	}
	if b, ok := set[key]; ok && b.active(now) {
		return b, nil
	}
	return threadBinding{}, errThreadNotOwned
}

// ResolveThread is the read-only callback for core.ResolveSendTarget for roots of the
// form om_…. base includes the displayed ref. A notice label never participates in routing.
func ResolveThread(ownerID, base, root string) (core.Party, error) {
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
	set, err := readThreads(state, root)
	if err != nil {
		return core.Party{}, err
	}
	if err := set.includeReceipts(root, now); err != nil {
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
	if len(set) > 0 {
		home, err := paths.Home()
		if err != nil {
			return core.Party{}, err
		}
		entries, err := Directory(home, state)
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
			result.Thread = root
		}
	}
	if !result.Remote {
		return core.Party{}, errThreadNotOwned
	}
	return result, nil
}

// trusted reports whether the active configuration still trusts the endpoint of key.
func (a *adapter) trusted(key string) bool {
	parts := strings.Split(key, "/")
	if !validPeerKey(key) || parts[2] != a.config.AppID || parts[3] != a.config.ChatID {
		return false
	}
	_, ok := a.peerFor(parts[4])
	return ok
}

func pruneThreads(state string, now time.Time) {
	dir := filepath.Join(state, "feishu-threads")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		root, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !f.Type().IsRegular() || !feishuMsgID.MatchString(root) {
			continue
		}
		set, err := readThreads(state, root)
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
