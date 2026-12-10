package slack

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

type presence struct {
	mu         sync.Mutex
	peers      map[string]peerRoster
	connection string
	joins      int
}

func (a *adapter) beginPresence(ctx context.Context, id Identity, generation string) error {
	b := &presence{connection: generation, peers: make(map[string]peerRoster)}
	for _, p := range a.config.Agents {
		if p.UserID == id.UserID || p.BotID == id.BotID {
			return errSelfPeer
		}
		key, err := PeerKey(id.TeamID, id.BotID, p.Channel, p.BotID, p.UserID)
		if err != nil {
			return err
		}
		b.peers[key] = peerRoster{peer: p, explicit: true}
	}
	if a.book == nil {
		a.repairThreads = true
	} // one recovery pass when the worker first connects
	a.identity = id
	a.book = b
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

func (a *adapter) writeDirectory(now time.Time) error {
	b := a.book
	b.mu.Lock()
	snap := directorySnapshot{a.status.Instance, b.connection, now.UnixMilli(), snapshotEntries(b.peers, now)}
	b.mu.Unlock()
	return store.WriteJSON(filepath.Join(a.dir, "directory.json"), snap)
}

func (a *adapter) peer(e messageEvent, edit, discover bool) (Peer, bool) {
	b := a.book
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.peers {
		p := r.peer
		if p.Channel != e.Channel {
			continue
		}
		if e.BotID == p.BotID {
			return p, e.User == "" || e.User == p.UserID
		}
		if e.User == p.UserID {
			return p, e.BotID == "" && (edit && p.Bridge || len(e.Files) > 0 && !p.Bridge)
		}
	}
	if !edit && discover && a.config.Discovery != nil && e.Channel == a.config.Discovery.Channel && botID.MatchString(e.BotID) && userID.MatchString(e.User) && e.Subtype != "file_share" {
		return Peer{Channel: e.Channel, BotID: e.BotID, UserID: e.User, Bridge: true}, true
	}
	return Peer{}, false
}
func stamp(s string) (int64, error) {
	if !slackTS.MatchString(s) {
		return 0, errors.New("invalid event timestamp")
	}
	seconds, micros, _ := strings.Cut(s, ".")
	// Parsing directly to microseconds preserves event order across Slack edits.
	return strconv.ParseInt(seconds+micros, 10, 64)
}

func (a *adapter) acceptRoster(ctx context.Context, e messageEvent, edit bool, ts string) (bool, error) {
	broadcast := a.config.Discovery != nil && e.Channel == a.config.Discovery.Channel && strings.HasPrefix(e.Text, "cross-ping/discovery/1 ")
	user := a.identity.UserID
	if broadcast {
		user = ""
	}
	packet, err := DecodePacket(user, e.Text)
	if err != nil || packet.Type != "roster" {
		return false, nil
	}
	if e.Thread != "" {
		return true, nil
	}
	seen, err := stamp(ts)
	if err != nil {
		return true, nil
	}
	now := time.Now()
	expiry := seen/1000 + 90000
	if expiry <= now.UnixMilli() {
		return true, nil
	}
	p, ok := a.peer(e, edit, broadcast)
	if !ok {
		return true, nil
	}
	if !p.Bridge || e.Edited.User != "" && e.Edited.User != p.UserID && e.Edited.User != p.BotID {
		return true, nil
	}
	if p.Name == "" {
		p.Name = packet.Host
	}
	key, err := PeerKey(a.identity.TeamID, a.identity.BotID, p.Channel, p.BotID, p.UserID)
	if err != nil || p.UserID == a.identity.UserID {
		return true, nil
	}
	b := a.book
	b.mu.Lock()
	prior := b.peers[key]
	if prior.at != "" {
		old, _ := stamp(prior.at)
		if old >= seen {
			b.mu.Unlock()
			return true, nil
		}
	}
	if prior.instance != packet.Instance {
		b.joins++
	}
	// Explicit aliases stay stable. A discovery host can rename itself.
	if broadcast && !prior.explicit {
		p.Name = packet.Host
	}
	b.peers[key] = peerRoster{explicit: prior.explicit, peer: p, sessions: packet.Sessions, at: ts, expires: expiry, instance: packet.Instance}
	b.mu.Unlock()
	return true, a.guard(ctx, func() error { return a.writeDirectory(now) })
}

func (a *adapter) expire(now time.Time) bool {
	b := a.book
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := false
	for key, r := range b.peers {
		if r.expires == 0 || r.expires > now.UnixMilli() {
			continue
		}
		if r.explicit {
			b.peers[key] = peerRoster{peer: r.peer, explicit: true}
		} else {
			delete(b.peers, key)
		}
		changed = true
	}
	return changed
}

type publication struct {
	ts     string
	roster []Advertisement
	at     time.Time
	joins  int
}

func (a *adapter) publishRosters(ctx context.Context) {
	cache := map[string]publication{}
	targets := []Peer{}
	if d := a.config.Discovery; d != nil {
		name := d.Name
		if name == "" {
			name = strings.ToLower(strings.TrimSpace(a.identity.User))
			if !hostName.MatchString(name) {
				name = strings.ToLower(a.identity.BotID)
			}
		}
		targets = append(targets, Peer{Name: name, Channel: d.Channel})
	}
	for _, p := range a.config.Agents {
		if p.Bridge {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return
	}
	interval := a.rosterInterval
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var retryAt time.Time
	for ctx.Err() == nil {
		now := time.Now()
		if a.expire(now) {
			// Readers also enforce each lease themselves if a disk update fails.
			if err := a.guard(ctx, func() error { return a.writeDirectory(now) }); err != nil && ctx.Err() == nil && a.log != nil {
				fmt.Fprintln(a.log, "Could not refresh the Slack directory.")
			}
		}
		if !now.Before(retryAt) && enabled(a.home) {
			retryAt = a.publishOnce(ctx, targets, cache, now)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *adapter) publishOnce(ctx context.Context, targets []Peer, cache map[string]publication, now time.Time) time.Time {
	local, err := a.online()
	if err != nil {
		return time.Time{}
	}
	entries := make([]Advertisement, 0, len(local))
	var display strings.Builder
	for _, s := range local {
		entry := Advertisement{ID: digest(s.Session), Name: s.Name, Provider: s.Provider, Status: s.Status, NoticeName: s.Notice(), Attachments: attach.Supported}
		if entry.valid() {
			entries = append(entries, entry)
		}
	}
	slices.SortFunc(entries, func(x, y Advertisement) int { return strings.Compare(x.ID, y.ID) })
	fmt.Fprintf(&display, "%d sessions online", len(entries))
	for _, e := range entries {
		fmt.Fprintf(&display, "\n%s · %s · %s", e.Name, e.Provider, e.Status)
	}
	a.book.mu.Lock()
	joins := a.book.joins
	a.book.mu.Unlock()
	for _, p := range targets {
		key := p.Channel + "/" + p.BotID
		last := cache[key]
		if last.ts != "" && last.joins == joins && now.Sub(last.at) < 30*time.Second && slices.Equal(last.roster, entries) {
			continue
		}
		at := now.UnixMilli()
		packet := Packet{Type: "roster", Sessions: entries, At: &at, Instance: a.book.connection}
		if p.UserID == "" {
			packet.Host = p.Name
		}
		text, err := EncodePacket(p.UserID, packet)
		if err != nil {
			continue
		}
		post := Post{Channel: p.Channel, Text: text, Blocks: PlainTextBlocks(display.String())}
		if ctx.Err() != nil || !enabled(a.home) {
			break
		}
		var ts string
		if last.ts == "" || p.UserID == "" && last.joins != joins {
			ts, err = a.client.PostMessage(ctx, post)
		} else {
			ts, err = a.client.UpdateRoster(ctx, post, last.ts)
		}
		if err == nil {
			cache[key] = publication{ts, entries, now, joins}
			continue
		}
		var api *APIError
		if errors.As(err, &api) {
			if api.RetryAfter > 0 {
				return time.Now().Add(api.RetryAfter)
			}
			switch api.Code {
			case "message_not_found", "edit_window_closed", "cant_update_message":
				delete(cache, key)
			}
		}
	}
	return time.Time{}
}
