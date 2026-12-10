package slack

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"envelope_id"`
	Payload json.RawMessage `json:"payload"`
}

// SocketHandler takes durable ownership in Stage before the socket acknowledges an envelope.
// Stage runs on the receive loop: limit it to local validation and persistence.
// Core delivery, Web API requests and peer ACKs belong on the routing worker.
// The connection context is canceled before Disconnected; hooks run serially.
type SocketHandler interface {
	Connected(context.Context, Identity, string) error
	Stage(context.Context, Envelope) error
	Disconnected() error
}

type socketTiming struct{ hello, idle, pong, sample, jump, retry time.Duration }

var normalSocketTiming = socketTiming{15 * time.Second, 30 * time.Second, 10 * time.Second, time.Second, 30 * time.Second, time.Second}

func newUUID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func clockJump(previous, now time.Time, limit time.Duration) bool {
	elapsed := now.Sub(previous)
	wall := now.Round(0).Sub(previous.Round(0))
	return elapsed > limit || (wall-elapsed).Abs() > limit
}

func (c *Client) Listen(ctx context.Context, h SocketHandler) error {
	return c.listen(ctx, h, normalSocketTiming)
}

func (c *Client) listen(ctx context.Context, h SocketHandler, t socketTiming) error {
	var identity Identity
	backoff := t.retry
	for ctx.Err() == nil {
		var err error
		if identity.BotID == "" {
			identity, err = c.AuthTest(ctx)
		}
		var url string
		if err == nil {
			url, err = c.OpenConnection(ctx)
		}
		var ready bool
		if err == nil {
			var conn *websocket.Conn
			dial, cancel := context.WithTimeout(ctx, t.hello)
			conn, _, err = websocket.Dial(dial, url, &websocket.DialOptions{HTTPClient: &http.Client{Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect}})
			cancel()
			if err == nil {
				ready, err = serveSocket(ctx, conn, h, identity, t)
				if ready {
					backoff = t.retry
					if cleanupErr := h.Disconnected(); cleanupErr != nil {
						return cleanupErr
					}
				}
			}
		}
		if errors.Is(err, errSelfPeer) || errors.Is(err, errInvalidIdentity) || errors.Is(err, errInvalidSocketURL) {
			return err
		}
		var apiErr *APIError
		delay := backoff
		if errors.As(err, &apiErr) {
			switch apiErr.Code {
			case "invalid_auth", "not_authed", "token_revoked", "account_inactive", "missing_scope", "not_allowed_token_type":
				return apiErr
			}
			delay = max(delay, apiErr.RetryAfter)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		backoff = min(60*time.Second, backoff*2)
	}
	return ctx.Err()
}

func serveSocket(parent context.Context, conn *websocket.Conn, h SocketHandler, id Identity, t socketTiming) (bool, error) {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); conn.CloseNow(); wg.Wait() }()
	conn.SetReadLimit(1 << 20)
	hello, stop := context.WithTimeout(ctx, t.hello)
	var frame Envelope
	err := wsjson.Read(hello, conn, &frame)
	stop()
	if err != nil || frame.Type != "hello" {
		return false, errors.New("Socket Mode hello failed")
	}
	if err = h.Connected(ctx, id, newUUID()); err != nil {
		return true, err
	}
	frames := make(chan Envelope)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(frames)
		for {
			var next Envelope
			if wsjson.Read(ctx, conn, &next) != nil {
				return
			}
			select {
			case frames <- next:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(t.sample)
	defer tick.Stop()
	previous := time.Now()
	lastActivity := previous
	var pong <-chan error
	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case e, ok := <-frames:
			if !ok || e.Type == "disconnect" {
				return true, errors.New("Socket Mode disconnected")
			}
			lastActivity = time.Now()
			if e.ID == "" {
				continue
			}
			if err = h.Stage(ctx, e); err != nil {
				return true, err
			}
			write, done := context.WithTimeout(ctx, t.pong)
			err = wsjson.Write(write, conn, struct {
				ID string `json:"envelope_id"`
			}{e.ID})
			done()
			if err != nil {
				return true, errors.New("Socket Mode acknowledgement failed")
			}
		case err := <-pong:
			if err != nil {
				return true, errors.New("Socket Mode ping failed")
			}
			pong = nil
			lastActivity = time.Now()
		case <-tick.C:
			now := time.Now()
			if clockJump(previous, now, t.jump) {
				return true, errors.New("Socket Mode clock jump")
			}
			previous = now
			if pong != nil || now.Sub(lastActivity) < t.idle {
				continue
			}
			result := make(chan error, 1)
			pong = result
			wg.Add(1)
			go func() {
				defer wg.Done()
				pingCtx, done := context.WithTimeout(ctx, t.pong)
				defer done()
				result <- conn.Ping(pingCtx)
			}()
		}
	}
}
