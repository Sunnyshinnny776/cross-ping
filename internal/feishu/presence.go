package feishu

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

type peerRoster struct {
	peer     Peer
	sessions []Advertisement
	at       int64 // roster message create_time, epoch ms
	heard    int64 // newest create_time of anything from this peer
	instance string
}

type presence struct {
	mu         sync.Mutex
	peers      map[string]peerRoster
	connection string
	joins      int
}

func (a *adapter) beginPresence(ctx context.Context, self, generation string) error {
	if a.book == nil {
		a.repairThreads = true
	} // one recovery pass when the worker first connects
	a.self = self
	// A reconnect keeps what peers last announced: there is no renewal that would restore it.
	next := &presence{connection: generation, peers: make(map[string]peerRoster)}
	if a.book != nil {
		next.peers = a.book.peers
	}
	a.book = next
	err := a.guard(ctx, func() error {
		if err := a.writeDirectory(time.Now()); err != nil {
			return err
		}
		a.status.Connection, a.status.Phase = generation, "connected"
		return store.WriteJSON(filepath.Join(a.dir, "status.json"), a.status)
	})
	if err != nil {
		return err
	}
	a.logf("connected")
	a.backgroundDone = make(chan struct{})
	go func() {
		defer close(a.backgroundDone)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); a.publishRosters(ctx) }()
		a.routeText(ctx)
		wg.Wait()
	}()
	return nil
}

func (a *adapter) roster(key string) (peerRoster, bool) {
	if a.book == nil {
		return peerRoster{}, false
	}
	a.book.mu.Lock()
	defer a.book.mu.Unlock()
	r, ok := a.book.peers[key]
	return r, ok
}

func (a *adapter) writeDirectory(now time.Time) error {
	b := a.book
	b.mu.Lock()
	snap := directorySnapshot{a.status.Instance, b.connection, now.UnixMilli(), snapshotEntries(b.peers)}
	b.mu.Unlock()
	return store.WriteJSON(filepath.Join(a.dir, "directory.json"), snap)
}

// acceptRoster replaces one peer's sessions with a newer announcement. An empty one
// is also how a stopping peer says that it goes offline.
func (a *adapter) acceptRoster(ctx context.Context, key string, m inbound, p Packet) error {
	parts := strings.Split(key, "/")
	peer, _ := a.peerFor(parts[4])
	b := a.book
	b.mu.Lock()
	prior := b.peers[key]
	if peer.Host == "" {
		peer.Host = p.Host
		if a.hostTaken(key, p.Host) {
			b.mu.Unlock()
			a.logf("Ignored a peer that calls itself %s, a name already in use. Set a host for each peer in feishu.json.", p.Host)
			return nil
		}
	}
	if prior.at >= m.Created {
		b.mu.Unlock()
		return nil
	}
	if prior.instance != p.Instance {
		b.joins++
	}
	b.peers[key] = peerRoster{peer: peer, sessions: p.Sessions, at: m.Created, heard: max(prior.heard, m.Created), instance: p.Instance}
	b.mu.Unlock()
	return a.guard(ctx, func() error { return a.writeDirectory(time.Now()) })
}

// hostTaken reports whether a name that a peer gave itself already means this device or another
// peer. Accepting it would show one device's messages under another's name. b.mu is held.
func (a *adapter) hostTaken(key, host string) bool {
	if strings.EqualFold(host, a.config.Host) {
		return true
	}
	for _, p := range a.config.Peers {
		if !strings.HasSuffix(key, "/"+p.OpenID) && strings.EqualFold(p.Host, host) {
			return true
		}
	}
	for other, r := range a.book.peers {
		if other != key && strings.EqualFold(r.peer.Host, host) {
			return true
		}
	}
	return false
}

// heard notes a message or confirmation from a peer. The directory shows minutes at best, so
// it is rewritten at most once a minute.
func (a *adapter) heard(ctx context.Context, key string, created int64) error {
	b := a.book
	if b == nil {
		return nil
	}
	b.mu.Lock()
	r, ok := b.peers[key]
	stale := ok && created-r.heard >= time.Minute.Milliseconds()
	if stale {
		r.heard = created
		b.peers[key] = r
	}
	b.mu.Unlock()
	if !stale {
		return nil
	}
	return a.guard(ctx, func() error { return a.writeDirectory(time.Now()) })
}

type publication struct {
	roster []Advertisement
	at     time.Time
	joins  int
	next   []Advertisement // a changed list waiting to settle
	since  time.Time
}

func (a *adapter) publishRosters(ctx context.Context) {
	ticker := time.NewTicker(a.rosterInterval)
	defer ticker.Stop()
	var last publication
	var retryAt time.Time
	for ctx.Err() == nil {
		now := time.Now()
		if !now.Before(retryAt) && enabled(a.home) {
			retryAt = a.publishOnce(ctx, &last, now)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// publishOnce announces the local sessions on connecting, when a peer joins, and once a change
// has settled, so that opening and closing sessions quickly does not flood the group.
func (a *adapter) publishOnce(ctx context.Context, last *publication, now time.Time) time.Time {
	local, err := a.online()
	if err != nil {
		return time.Time{}
	}
	entries := make([]Advertisement, 0, len(local))
	for _, s := range local {
		entry := Advertisement{ID: digest(s.Session), Name: s.Name, Provider: s.Provider, NoticeName: s.Notice(), Attachments: attach.Supported}
		if entry.valid() {
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(x, y Advertisement) int { return strings.Compare(x.ID, y.ID) })
	a.book.mu.Lock()
	joins := a.book.joins
	a.book.mu.Unlock()
	if !last.at.IsZero() && last.joins == joins {
		if slices.Equal(last.roster, entries) {
			last.next = nil
			return time.Time{}
		}
		if last.next == nil || !slices.Equal(last.next, entries) {
			last.next, last.since = entries, now
		}
		if now.Sub(last.since) < a.settle {
			return time.Time{}
		}
	}
	at := now.UnixMilli()
	message, err := EncodeRoster(a.peerIDs(), Packet{Type: "roster", Sessions: entries, At: &at, Instance: a.book.connection, Host: a.config.Host}, false)
	if err != nil || ctx.Err() != nil || !enabled(a.home) {
		return time.Time{}
	}
	if _, err = a.client.Send(ctx, a.config.ChatID, "", message, ""); err != nil {
		var api *APIError
		if errors.As(err, &api) && api.RetryAfter > 0 {
			return time.Now().Add(api.RetryAfter)
		}
		return time.Now().Add(time.Second)
	}
	*last = publication{roster: entries, at: now, joins: joins}
	a.announced = true
	return time.Time{}
}

func (a *adapter) peerIDs() []string {
	to := make([]string, 0, len(a.config.Peers))
	for _, p := range a.config.Peers {
		to = append(to, p.OpenID)
	}
	return to
}

// sayOffline tells peers that this worker is stopping, so that they drop its sessions at
// once. It is best effort: after a crash or a global disable, peers show when they last heard
// from this device instead.
func (a *adapter) sayOffline() {
	if !a.announced || !enabled(a.home) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), farewell)
	defer cancel()
	at := time.Now().UnixMilli()
	message, err := EncodeRoster(a.peerIDs(), Packet{Type: "roster", Sessions: []Advertisement{}, At: &at, Instance: a.book.connection, Host: a.config.Host}, true)
	if err == nil {
		_, err = a.client.Send(ctx, a.config.ChatID, "", message, "")
	}
	if err != nil {
		a.logf("Could not announce that this device is going offline.")
	}
}
