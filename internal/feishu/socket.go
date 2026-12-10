package feishu

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// socketHandler takes durable ownership in Stage before the frame is answered.
// Stage runs on the receive loop: limit it to local validation and persistence.
// The connection context is canceled before Disconnected; hooks run serially.
type socketHandler interface {
	Connected(ctx context.Context, self, connection string) error
	Stage(ctx context.Context, payload []byte) error
	Disconnected() error
}

type socketTiming struct{ dial, maxPing, pong, sample, jump, retry, parts time.Duration }

var normalSocketTiming = socketTiming{15 * time.Second, 30 * time.Second, 10 * time.Second, time.Second, 30 * time.Second, time.Second, 5 * time.Second}

// Endpoint codes that a later attempt can overcome: busy, internal error, connection limit.
var retryableEndpoint = map[int]bool{1: true, 1000040343: true, 1000040350: true}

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

// fatal reports an error that retrying cannot fix: bad credentials, scopes or identity.
func fatal(err error) bool {
	var api *APIError
	if errors.As(err, &api) {
		return api.Code != 0 && api.RetryAfter == 0 && !retryableEndpoint[api.Code]
	}
	return errors.Is(err, errInvalidIdentity) || errors.Is(err, errInvalidSocket) || errors.Is(err, errSelfPeer)
}

func (c *Client) Listen(ctx context.Context, h socketHandler) error {
	return c.listen(ctx, h, normalSocketTiming)
}

func (c *Client) listen(ctx context.Context, h socketHandler, t socketTiming) error {
	var self string
	backoff := t.retry
	for ctx.Err() == nil {
		var err error
		if self == "" {
			self, err = c.BotOpenID(ctx)
		}
		var endpoint string
		var interval time.Duration
		if err == nil {
			endpoint, interval, err = c.Endpoint(ctx)
		}
		if err == nil {
			var conn *websocket.Conn
			dial, cancel := context.WithTimeout(ctx, t.dial)
			conn, _, err = websocket.Dial(dial, endpoint, &websocket.DialOptions{HTTPClient: &http.Client{Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect}})
			cancel()
			if err == nil {
				var ready bool
				ready, err = serveSocket(ctx, conn, h, self, serviceID(endpoint), interval, t)
				if ready {
					backoff = t.retry
					if cleanupErr := h.Disconnected(); cleanupErr != nil {
						return cleanupErr
					}
				}
			} else {
				err = errors.New("Feishu long connection failed")
			}
		}
		if fatal(err) {
			return err
		}
		delay := backoff
		var api *APIError
		if errors.As(err, &api) {
			delay = max(delay, api.RetryAfter)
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

func serviceID(endpoint string) int32 {
	u, err := url.Parse(endpoint)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(u.Query().Get("service_id"), 10, 32)
	if err != nil {
		return 0
	}
	return int32(n)
}

// parts reassembles split data frames by message ID.
type parts struct {
	since time.Time
	got   [][]byte
	size  int
}

func reassemble(pending map[string]*parts, f Frame, now time.Time, t socketTiming) ([]byte, bool) {
	for id, p := range pending {
		if now.Sub(p.since) > t.parts {
			delete(pending, id)
		}
	}
	sum, seq, id := f.intHeader("sum"), f.intHeader("seq"), f.header("message_id")
	if sum <= 1 {
		return f.Payload, true
	}
	if sum > 64 || seq < 0 || seq >= sum || id == "" {
		return nil, false
	}
	p := pending[id]
	if p == nil {
		if len(pending) >= 64 {
			return nil, false
		}
		p = &parts{since: now, got: make([][]byte, sum)}
		pending[id] = p
	}
	if len(p.got) != sum || p.got[seq] != nil {
		return nil, false
	}
	p.size += len(f.Payload)
	if p.size > maxFrame {
		delete(pending, id)
		return nil, false
	}
	p.got[seq] = append([]byte{}, f.Payload...)
	var whole []byte
	for _, b := range p.got {
		if b == nil {
			return nil, false
		}
		whole = append(whole, b...)
	}
	delete(pending, id)
	return whole, true
}

func serveSocket(parent context.Context, conn *websocket.Conn, h socketHandler, self string, service int32, interval time.Duration, t socketTiming) (bool, error) {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); conn.CloseNow(); wg.Wait() }()
	conn.SetReadLimit(maxFrame + 1024)
	if err := h.Connected(ctx, self, newUUID()); err != nil {
		return true, err
	}
	frames := make(chan Frame)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(frames)
		for {
			kind, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if kind != websocket.MessageBinary {
				continue
			}
			f, err := UnmarshalFrame(b)
			if err != nil {
				continue
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	write := func(f Frame) error {
		w, done := context.WithTimeout(ctx, t.pong)
		defer done()
		return conn.Write(w, websocket.MessageBinary, f.Marshal())
	}
	pingEvery := func() time.Duration {
		if interval <= 0 || interval > t.maxPing {
			return t.maxPing
		}
		return interval
	}
	ping := Frame{Service: service, Method: methodControl, Headers: []Header{{"type", "ping"}}}
	if err := write(ping); err != nil {
		return true, errors.New("Feishu ping failed")
	}
	tick := time.NewTicker(t.sample)
	defer tick.Stop()
	previous := time.Now()
	pingAt, pongBy := previous.Add(pingEvery()), previous.Add(t.pong)
	pending := map[string]*parts{}
	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case f, ok := <-frames:
			if !ok {
				return true, errors.New("Feishu long connection closed")
			}
			if f.Method == methodControl {
				if f.header("type") == "pong" {
					pongBy = time.Time{}
					var conf socketConfig
					if len(f.Payload) > 0 && json.Unmarshal(f.Payload, &conf) == nil && conf.PingInterval > 0 {
						interval = time.Duration(conf.PingInterval) * time.Second
					}
				}
				continue
			}
			if f.Method != methodData {
				continue
			}
			started := time.Now()
			payload, whole := reassemble(pending, f, started, t)
			if !whole {
				continue
			}
			code := 200
			if f.header("type") == "event" {
				if err := h.Stage(ctx, payload); err != nil {
					if ctx.Err() != nil {
						return true, ctx.Err()
					}
					code = 500
				}
			}
			f.Headers = append(f.Headers, Header{"biz_rt", strconv.FormatInt(time.Since(started).Milliseconds(), 10)})
			f.Payload = []byte(fmt.Sprintf(`{"code":%d,"headers":null,"data":null}`, code))
			if err := write(f); err != nil {
				return true, errors.New("Feishu event answer failed")
			}
		case <-tick.C:
			now := time.Now()
			if clockJump(previous, now, t.jump) {
				return true, errors.New("Feishu long connection clock jump")
			}
			previous = now
			if !pongBy.IsZero() && now.After(pongBy) {
				return true, errors.New("Feishu pong missing")
			}
			if now.Before(pingAt) {
				continue
			}
			if err := write(ping); err != nil {
				return true, errors.New("Feishu ping failed")
			}
			pingAt = now.Add(pingEvery())
			if pongBy.IsZero() {
				pongBy = now.Add(t.pong)
			}
		}
	}
}
