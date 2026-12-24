package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/retry"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

var errSelfPeer = errors.New("A peer in feishu.json is this app's own bot.")

// Roster timing: look for local changes every check and announce one once it has
// lasted for settle. A stopping worker spends at most farewell on its offline notice.
const (
	rosterCheck  = 5 * time.Second
	rosterSettle = 10 * time.Second
	farewell     = 2 * time.Second
)

type adapter struct {
	*worker
	config         config
	self           string // this app's bot open_id
	client         *Client
	online         func() ([]store.Session, error)
	outbox         func() ([]core.Message, error)
	rosterInterval time.Duration
	settle         time.Duration
	retries        retry.Schedule // used by the routing goroutine only
	oldPeer        sync.Once
	announced      bool // a roster was posted; written by the publisher, read after it ends
	book           *presence
	backgroundDone chan struct{}
	repairThreads  bool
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
		return newAdapter(w, cfg, NewClient(OpenAPI, cfg.AppID, cfg.AppSecret, nil)).serve(run, normalSocketTiming)
	})
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	if auto && errors.Is(err, errRunning) {
		return nil
	}
	return err
}

func newAdapter(w *worker, cfg config, c *Client) *adapter {
	return &adapter{worker: w, config: cfg, client: c, online: store.ChannelOnline, outbox: claimOutbox,
		rosterInterval: rosterCheck, settle: rosterSettle}
}

// startMaintenance is a variable so that a test need not wait for the minute ticker.
var startMaintenance = core.StartAttachmentMaintenance

// serve keeps the connection and, for as long as the worker lives, the shared attachment
// maintenance check: it also runs while Feishu is unreachable.
func (a *adapter) serve(ctx context.Context, t socketTiming) error {
	stop := startMaintenance(ctx, func(err error) { a.logf("attachment maintenance: %v", err) })
	defer stop()
	err := a.client.listen(ctx, a, t)
	if ctx.Err() != nil {
		a.sayOffline()
	}
	return err
}

func (a *adapter) Connected(ctx context.Context, self, connection string) error {
	for _, p := range a.config.Peers {
		if p.OpenID == self {
			return errSelfPeer
		}
	}
	return a.beginPresence(ctx, self, connection)
}

func (a *adapter) Disconnected() error {
	err := a.phase(context.Background(), "reconnecting", "")
	if a.backgroundDone != nil {
		<-a.backgroundDone
		a.backgroundDone = nil
	}
	return err
}

func (a *adapter) logf(format string, args ...any) {
	if a.log != nil {
		fmt.Fprintf(a.log, "%s "+format+"\n", append([]any{time.Now().UTC().Format(time.RFC3339)}, args...)...)
	}
}

// event is the part of an im.message.receive_v1 callback (schema 2.0) the adapter reads.
type event struct {
	Schema string `json:"schema"`
	Header struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
		AppID     string `json:"app_id"`
		TenantKey string `json:"tenant_key"`
	} `json:"header"`
	Event struct {
		Sender struct {
			SenderID struct {
				OpenID string `json:"open_id"`
			} `json:"sender_id"`
			SenderType string `json:"sender_type"`
		} `json:"sender"`
		Message struct {
			MessageID   string `json:"message_id"`
			RootID      string `json:"root_id"`
			CreateTime  string `json:"create_time"`
			ChatID      string `json:"chat_id"`
			ChatType    string `json:"chat_type"`
			MessageType string `json:"message_type"`
			Content     string `json:"content"`
			Mentions    []struct {
				ID struct {
					OpenID string `json:"open_id"`
				} `json:"id"`
			} `json:"mentions"`
		} `json:"message"`
	} `json:"event"`
}

// inbound is the authenticated message a staged event carries.
type inbound struct {
	ID      string `json:"messageId"`
	Root    string `json:"root,omitempty"` // empty for a top-level message
	Created int64  `json:"createdAt"`
	Packet  Packet `json:"packet"`
}

// thread is the root message that a reply or ACK to this message belongs under.
func (m inbound) thread() string {
	if m.Root != "" {
		return m.Root
	}
	return m.ID
}

type stagedEvent struct {
	EventID      string  `json:"eventId"`
	Peer         string  `json:"peerKey"`
	Day          string  `json:"downloadDay"` // receiver-local date of first intake
	At           int64   `json:"at"`
	RegisteredBy int64   `json:"registrationDeadline,omitempty"`
	Message      inbound `json:"message"`
}

func (a *adapter) peerFor(open string) (Peer, bool) {
	for _, p := range a.config.Peers {
		if p.OpenID == open {
			return p, true
		}
	}
	return Peer{}, false
}

// authenticate accepts only a message that a configured peer bot posted in the configured group
// and that mentions this bot. It returns the peer key and decoded message, or ok false.
func (a *adapter) authenticate(payload []byte) (e event, key string, m inbound, p Packet, ok bool) {
	if json.Unmarshal(payload, &e) != nil || e.Schema != "2.0" || e.Header.EventType != "im.message.receive_v1" || e.Header.AppID != a.config.AppID {
		return e, "", m, p, false
	}
	msg := e.Event.Message
	sender := e.Event.Sender.SenderID.OpenID
	if msg.ChatID != a.config.ChatID || msg.ChatType != "group" || e.Event.Sender.SenderType != "bot" ||
		!eventID.MatchString(e.Header.EventID) || !feishuMsgID.MatchString(msg.MessageID) || msg.RootID != "" && !feishuMsgID.MatchString(msg.RootID) {
		return e, "", m, p, false
	}
	if _, known := a.peerFor(sender); !known || sender == a.self {
		return e, "", m, p, false
	}
	mentioned := false
	for _, mention := range msg.Mentions {
		mentioned = mentioned || mention.ID.OpenID == a.self
	}
	created, err := strconv.ParseInt(msg.CreateTime, 10, 64)
	if !mentioned || err != nil || created <= 0 {
		return e, "", m, p, false
	}
	p, err = Decode(msg.MessageType, msg.Content)
	if errors.Is(err, errOldWire) {
		a.oldPeer.Do(func() { a.logf("%v", err) })
	}
	if err != nil && !(errors.Is(err, errAltered) && p.Type == "altered") {
		return e, "", m, p, false
	}
	if key, err = PeerKey(e.Header.TenantKey, a.config.AppID, msg.ChatID, sender); err != nil {
		return e, "", m, p, false
	}
	return e, key, inbound{msg.MessageID, msg.RootID, created, p}, p, true
}

// Stage stores only authenticated, addressed messages. The Feishu event
// ID survives redelivery; the wire ID deduplicates the message itself later.
func (a *adapter) Stage(ctx context.Context, payload []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	e, key, m, p, ok := a.authenticate(payload)
	if !ok {
		return nil
	}
	if p.Type == "roster" {
		if m.Root == "" {
			return a.acceptRoster(ctx, key, m, p)
		}
		return nil
	}
	if err := a.heard(ctx, key, m.Created); err != nil {
		return err
	}
	name, err := stagedID(key, e.Header.EventID)
	if err != nil {
		return nil
	}
	dir := filepath.Join(a.state, "feishu-events")
	if err = paths.Prepare(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, name+".json")
	if _, err = os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	now := time.Now()
	var registeredBy int64
	if _, ok := a.roster(key); !ok {
		registeredBy = now.Add(90 * time.Second).UnixMilli()
	}
	return store.WriteJSON(path, stagedEvent{e.Header.EventID, key, now.Format("2006-01-02"), now.UnixMilli(), registeredBy, m})
}

func isFeishu(p core.Party) bool { return p.Channel == store.ChannelFeishu }
