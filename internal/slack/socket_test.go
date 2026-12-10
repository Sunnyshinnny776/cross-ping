package slack

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/slack/slacktest"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type socketRecorder struct {
	ready chan string
	stage func(context.Context, Envelope) error
}

func (r socketRecorder) Connected(_ context.Context, _ Identity, id string) error {
	r.ready <- id
	return nil
}
func (r socketRecorder) Disconnected() error                         { return nil }
func (r socketRecorder) Stage(ctx context.Context, e Envelope) error { return r.stage(ctx, e) }

func TestSocketStageAndReconnect(t *testing.T) {
	testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := slacktest.New(t)
	app := s.AddApp()
	c := NewClient(s.URL+"/api", app.AppToken, app.BotToken, s.Client().Transport)
	var calls atomic.Int32
	rec := socketRecorder{make(chan string, 2), func(ctx context.Context, e Envelope) error {
		if calls.Add(1) == 1 {
			return errors.New("stage failed")
		}
		return nil
	}}
	done := make(chan error, 1)
	timing := normalSocketTiming
	timing.retry = time.Millisecond
	go func() { done <- c.listen(ctx, rec, timing) }()
	t.Cleanup(func() { cancel(); <-done })
	ready := func() string {
		select {
		case id := <-rec.ready:
			return id
		case <-ctx.Done():
			t.Fatal("no hello")
			return ""
		}
	}
	first := ready()
	for i := 0; i < 2; i++ {
		if _, err := c.PostMessage(ctx, Post{Channel: "C1", Text: "test"}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if ready() == first {
				t.Fatal("reconnected with stale instance")
			}
			select {
			case a := <-s.Acks:
				t.Fatalf("early ACK %+v", a)
			default:
			}
		}
	}
	select {
	case a := <-s.Acks:
		if a.EnvelopeID == "" {
			t.Fatal("empty ACK")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if calls.Load() != 2 {
		t.Fatalf("stage calls %d", calls.Load())
	}
}

func TestSocketPongDeadline(t *testing.T) {
	testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	seen := make(chan struct{}, 1)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OnPingReceived: func(context.Context, []byte) bool {
			select {
			case seen <- struct{}{}:
			default:
			}
			return false
		}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		if wsjson.Write(r.Context(), c, Envelope{Type: "hello"}) != nil {
			return
		}
		_, _, _ = c.Read(r.Context())
	}))
	defer s.Close()
	conn, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(s.URL, "https"), &websocket.DialOptions{HTTPClient: s.Client()})
	if err != nil {
		t.Fatal(err)
	}
	timing := socketTiming{time.Second, 20 * time.Millisecond, 50 * time.Millisecond, 5 * time.Millisecond, time.Second, time.Millisecond}
	ready, err := serveSocket(ctx, conn, socketRecorder{ready: make(chan string, 1)}, Identity{}, timing)
	if !ready || err == nil || ctx.Err() != nil {
		t.Fatalf("deadline: %v %v", ready, err)
	}
	select {
	case <-seen:
	default:
		t.Fatal("no socket ping")
	}
}

func TestSleepGap(t *testing.T) {
	now := time.Now()
	if clockJump(now, now.Add(time.Second), 30*time.Second) || !clockJump(now, now.Add(time.Minute), 30*time.Second) {
		t.Fatal("wrong suspend threshold")
	}
}
