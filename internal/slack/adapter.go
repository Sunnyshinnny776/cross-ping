package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/retry"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

var errSelfPeer = errors.New("A Slack peer cannot be this adapter.")

type adapter struct {
	*worker
	config         config
	identity       Identity
	client         *Client
	online         func() ([]store.Session, error)
	rosterInterval time.Duration
	book           *presence
	backgroundDone chan struct{}
	repairThreads  bool
	retries        retry.Schedule // used by the routing goroutine only
}

func runAdapter(ctx context.Context, l layout, auto bool) error {
	if !enabled(l.home) {
		if auto {
			return nil
		}
		return errors.New("Run cross-ping enable first.")
	}
	cfg, err := readRunConfig(l.home, auto)
	if auto && (errors.Is(err, os.ErrNotExist) || err == nil && !cfg.Enabled) {
		return nil
	}
	if err != nil {
		return err
	}
	run, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = runWorker(run, l, func(run context.Context, w *worker) error {
		if !enabled(l.home) {
			return nil
		}
		if auto {
			current, err := readRunConfig(l.home, true)
			if err != nil {
				return err
			}
			if !current.Enabled {
				return nil
			}
			cfg = current
		}
		if err := recoverPosts(); err != nil {
			return err
		}
		c := NewClient(WebAPI, cfg.AppToken, cfg.BotToken, nil)
		a := &adapter{worker: w, config: cfg, client: c, online: store.ChannelOnline, rosterInterval: 5 * time.Second}
		stopMaintenance := core.StartAttachmentMaintenance(run, func(err error) {
			fmt.Fprintf(w.log, "%s attachment maintenance: %v\n", time.Now().UTC().Format(time.RFC3339), err)
		})
		defer stopMaintenance()
		return c.Listen(run, a)
	})
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	if auto && errors.Is(err, errRunning) {
		return nil
	}
	return err
}

func (a *adapter) Connected(ctx context.Context, id Identity, connection string) error {
	return a.beginPresence(ctx, id, connection)
}
func (a *adapter) Disconnected() error {
	err := a.phase(context.Background(), "reconnecting", "")
	if a.backgroundDone != nil {
		<-a.backgroundDone
		a.backgroundDone = nil
	}
	return err
}

type messageEvent struct {
	Type       string `json:"type"`
	Subtype    string `json:"subtype,omitempty"`
	Channel    string `json:"channel"`
	BotID      string `json:"bot_id,omitempty"`
	User       string `json:"user,omitempty"`
	Text       string `json:"text,omitempty"`
	TS         string `json:"ts"`
	Thread     string `json:"thread_ts,omitempty"`
	EventTS    string `json:"event_ts,omitempty"`
	Team       string `json:"team,omitempty"`
	BotProfile struct {
		ID   string `json:"id"`
		User string `json:"user_id"`
		Team string `json:"team_id"`
	} `json:"bot_profile,omitzero"`
	Edited struct {
		User string `json:"user"`
	} `json:"edited,omitzero"`
	Message *messageEvent `json:"message,omitempty"`
	Files   []struct {
		ID string `json:"id"`
	} `json:"files,omitempty"`
}

type callback struct {
	Type  string       `json:"type"`
	ID    string       `json:"event_id"`
	Team  string       `json:"team_id"`
	Event messageEvent `json:"event"`
}

// Stage stores only authenticated, addressed messages. The event ID, rather than the
// socket envelope ID, survives Slack redelivery to a fresh connection.
func (a *adapter) Stage(ctx context.Context, envelope Envelope) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if envelope.Type != "events_api" {
		return nil
	}
	var payload callback
	if json.Unmarshal(envelope.Payload, &payload) != nil || payload.Type != "event_callback" || payload.Team != a.identity.TeamID || !eventID.MatchString(payload.ID) {
		return nil
	}
	e := payload.Event
	ts := e.EventTS
	if ts == "" {
		ts = e.TS
	}
	edit := e.Subtype == "message_changed"
	if edit {
		if e.Type != "message" || e.Message == nil {
			return nil
		}
		channel := e.Channel
		e = *e.Message
		e.Channel = channel
	}
	if e.Type != "message" || !slackTS.MatchString(e.TS) || e.Thread != "" && !slackTS.MatchString(e.Thread) {
		return nil
	}
	if e.Subtype != "" && e.Subtype != "bot_message" && e.Subtype != "file_share" {
		return nil
	}
	if e.BotID != "" && e.BotProfile.ID != "" && e.BotID != e.BotProfile.ID || e.User != "" && e.BotProfile.User != "" && e.User != e.BotProfile.User {
		return nil
	}
	if e.BotID == "" {
		e.BotID = e.BotProfile.ID
	}
	if e.User == "" {
		e.User = e.BotProfile.User
	}
	if e.Team != "" && e.Team != payload.Team || e.BotProfile.Team != "" && e.BotProfile.Team != payload.Team {
		return nil
	}
	if e.User == a.identity.UserID || e.BotID == a.identity.BotID {
		return nil
	}
	if handled, err := a.acceptRoster(ctx, e, edit, ts); handled || err != nil {
		return err
	}
	if edit {
		return nil
	}
	p, ok := a.peer(e, false, true)
	if !ok {
		return nil
	}
	if !p.Bridge && (len(e.Files) > 8 || e.Subtype == "file_share" && len(e.Files) == 0) {
		return nil
	}
	for _, f := range e.Files {
		if !fileID.MatchString(f.ID) {
			return nil
		}
	}
	if p.Bridge {
		packet, err := DecodePacket(a.identity.UserID, e.Text)
		if err != nil || packet.Type == "roster" {
			return nil
		}
	} else if e.Thread == "" && !strings.HasPrefix(e.Text, "<@"+a.identity.UserID+">") {
		return nil
	}
	key, err := PeerKey(payload.Team, a.identity.BotID, p.Channel, p.BotID, p.UserID)
	if err != nil {
		return nil
	}
	eventKey, err := InboundID(key, payload.ID)
	if err != nil {
		return err
	}
	dir := filepath.Join(a.state, "slack-events")
	if err = paths.Prepare(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, eventKey+".json")
	if _, err = os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	now := time.Now()
	var registeredBy int64
	if p.Bridge && a.config.Discovery != nil && p.Channel == a.config.Discovery.Channel {
		a.book.mu.Lock()
		r := a.book.peers[key]
		a.book.mu.Unlock()
		if !r.explicit && r.expires <= now.UnixMilli() {
			registeredBy = now.Add(90 * time.Second).UnixMilli()
		}
	}
	return store.WriteJSON(path, stagedEvent{payload.ID, key, now.Format("2006-01-02"), now.UnixMilli(), registeredBy, e})
}

type stagedEvent struct {
	EventID      string       `json:"eventId"`
	Peer         string       `json:"peerKey"`
	Day          string       `json:"downloadDay"`
	At           int64        `json:"at"`
	RegisteredBy int64        `json:"registrationDeadline,omitempty"`
	Event        messageEvent `json:"event"`
}
