package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"unicode"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

var errDiscoverRunning = errors.New("Feishu is busy. Close any other discovery session or run cross-ping feishu stop before retrying discovery.")

// runDiscover prints the identities a person's double mention reveals. It holds
// the home lock, so the adapter cannot start and share this app's events meanwhile.
func runDiscover(ctx context.Context, l layout, out io.Writer) error {
	cfg, err := readCredentials(l.home)
	if err != nil {
		return err
	}
	run, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = listenDiscover(run, l, NewClient(OpenAPI, cfg.AppID, cfg.AppSecret, nil), &discoverer{out: out, chat: cfg.ChatID})
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

func listenDiscover(ctx context.Context, l layout, client *Client, d *discoverer) error {
	if err := l.prepare(); err != nil {
		return err
	}
	var owner *store.Lock
	err := l.guard(ctx, func() error {
		var ok bool
		var e error
		owner, ok, e = store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
		if e == nil && !ok {
			e = errDiscoverRunning
		}
		return e
	})
	if err != nil {
		return err
	}
	defer owner.Release()
	return client.Listen(ctx, d)
}

type discoverer struct {
	self  string
	found func(chat, peer, name string)
	out   io.Writer
	chat  string
}

func (d *discoverer) Connected(_ context.Context, self, _ string) error {
	d.self = self
	if d.found != nil {
		fmt.Fprintf(d.out, "Connected for discovery. This app's bot open_id: %s\n", self)
		fmt.Fprintln(d.out, "Save the long connection and im.message.receive_v1 in the Feishu console, publish permissions, and add both bots to the dedicated group. Send one message there mentioning exactly these two bots.")
		return nil
	}
	fmt.Fprintf(d.out, "Connected. This app's bot open_id: %s\nAsk someone to send one group message that mentions both bots. Press Ctrl-C to stop.\n", self)
	return nil
}

func (d *discoverer) Disconnected() error {
	if d.found == nil {
		fmt.Fprintln(d.out, "Disconnected; reconnecting.")
	}
	return nil
}

// Stage ignores message content. Setup only considers a person mentioning this bot and one other identity.
func (d *discoverer) Stage(_ context.Context, payload []byte) error {
	var e struct {
		Header struct {
			EventType string `json:"event_type"`
		} `json:"header"`
		Event struct {
			Sender struct {
				SenderID struct {
					OpenID string `json:"open_id"`
				} `json:"sender_id"`
				SenderType string `json:"sender_type"`
			} `json:"sender"`
			Message struct {
				ChatID   string `json:"chat_id"`
				ChatType string `json:"chat_type"`
				Mentions []struct {
					ID struct {
						OpenID string `json:"open_id"`
					} `json:"id"`
					Name string `json:"name"`
				} `json:"mentions"`
			} `json:"message"`
		} `json:"event"`
	}
	if json.Unmarshal(payload, &e) != nil || e.Header.EventType != "im.message.receive_v1" || e.Event.Message.ChatType != "group" ||
		d.chat != "" && e.Event.Message.ChatID != d.chat {
		return nil
	}
	m := e.Event.Message
	if d.found != nil {
		if e.Event.Sender.SenderType != "user" || !chatID.MatchString(m.ChatID) || len(m.Mentions) != 2 || !openID.MatchString(d.self) {
			return nil
		}
		for i, mention := range m.Mentions {
			peer := m.Mentions[1-i]
			if mention.ID.OpenID == d.self && peer.ID.OpenID != d.self && openID.MatchString(peer.ID.OpenID) {
				d.found(m.ChatID, peer.ID.OpenID, safe(peer.Name))
			}
		}
		return nil
	}
	fmt.Fprintf(d.out, "chat_id %s · sender %s %s\n", safe(m.ChatID), safe(e.Event.Sender.SenderType), safe(e.Event.Sender.SenderID.OpenID))
	for _, mention := range m.Mentions {
		fmt.Fprintf(d.out, "  mentions %s (%s)\n", safe(mention.ID.OpenID), safe(mention.Name))
	}
	return nil
}

// safe keeps one printable line of at most 80 bytes. Names come from group members, so nothing
// in them may control the terminal or reorder the line.
func safe(s string) string {
	b := []rune{}
	for _, r := range s {
		if unicode.IsControl(r) || len(string(b))+len(string(r)) > 80 {
			break
		}
		if unicode.Is(unicode.Bidi_Control, r) {
			continue
		}
		b = append(b, r)
	}
	return string(b)
}
