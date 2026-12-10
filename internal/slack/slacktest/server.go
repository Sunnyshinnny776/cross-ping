// Package slacktest provides a loopback TLS Web API and Socket Mode service for adapter tests.
// Apps share one test workspace. Every connected app receives channel messages and edits.
package slacktest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type App struct{ AppToken, BotToken, BotID, UserID string }

type Ack struct {
	EnvelopeID string `json:"envelope_id"`
	BotID      string `json:"-"`
}

type Server struct {
	*httptest.Server
	Acks              <-chan Ack
	acks              chan Ack
	mu                sync.Mutex
	apps              []App
	next              int
	tickets           map[string]App
	connections       map[*websocket.Conn]App
	files             map[string]*hostedFile
	completeCalls     int
	loseCompletion    bool
	failFiles         map[string]bool
	messages          map[string]event
	heldReplies       map[string]chan struct{}
	throttles         map[string]int
	dropBot, dropText string
	dropped           chan struct{}
	stopped           chan struct{}
}

func New(t testing.TB) *Server {
	t.Helper()
	acks := make(chan Ack, 32)
	s := &Server{acks: acks, Acks: acks, tickets: make(map[string]App), connections: make(map[*websocket.Conn]App),
		messages: make(map[string]event), files: make(map[string]*hostedFile), throttles: make(map[string]int), heldReplies: make(map[string]chan struct{}), stopped: make(chan struct{})}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		close(s.stopped)
		s.mu.Lock()
		for conn := range s.connections {
			conn.CloseNow()
		}
		s.mu.Unlock()
		s.Server.Close()
	})
	return s
}

func (s *Server) AddApp() App {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := strconv.Itoa(len(s.apps) + 1)
	app := App{"xapp-test-" + id, "xoxb-test-" + id, "B" + id, "U" + id}
	s.apps = append(s.apps, app)
	return app
}

// ThreadTexts returns the fallback text of replies actually posted to a test thread.
func (s *Server) ThreadTexts(channel, parent string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var texts []string
	for _, m := range s.messages {
		if m.Channel == channel && m.ThreadTS == parent {
			texts = append(texts, m.Text)
		}
	}
	return texts
}

// HoldThreadReplies delays this app's threaded posts until the caller releases them.
// A test can observe the posted receipt independently of the peer acknowledgement.
func (s *Server) HoldThreadReplies(app App) func() {
	gate := make(chan struct{})
	s.mu.Lock()
	s.heldReplies[app.BotID] = gate
	s.mu.Unlock()
	return sync.OnceFunc(func() { s.mu.Lock(); delete(s.heldReplies, app.BotID); close(gate); s.mu.Unlock() })
}

// LimitNext returns HTTP 429 once for the named Web API method.
func (s *Server) LimitNext(method string, seconds int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.throttles[method] = seconds
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/files/") {
		s.fileBytes(w, r)
		return
	}
	if r.URL.Path == "/socket" {
		s.socket(w, r)
		return
	}
	method, ok := strings.CutPrefix(r.URL.Path, "/api/")
	verb := http.MethodPost
	if method == "files.info" {
		verb = http.MethodGet
	}
	if !ok || r.Method != verb {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	auth := r.Header.Get("Authorization")
	s.mu.Lock()
	if seconds, limited := s.throttles[method]; limited {
		delete(s.throttles, method)
		s.mu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var app App
	for _, a := range s.apps {
		token := a.BotToken
		if method == "apps.connections.open" {
			token = a.AppToken
		}
		if auth == "Bearer "+token {
			app = a
			break
		}
	}
	s.mu.Unlock()
	respond := json.NewEncoder(w)
	if app.BotID == "" {
		respond.Encode(map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	switch method {
	case "auth.test":
		respond.Encode(map[string]any{"ok": true, "team_id": "T1", "bot_id": app.BotID, "user_id": app.UserID, "user": "bot" + app.UserID})
	case "apps.connections.open":
		s.mu.Lock()
		s.next++
		ticket := strconv.Itoa(s.next)
		s.tickets[ticket] = app
		s.mu.Unlock()
		respond.Encode(map[string]any{"ok": true, "url": "wss" + strings.TrimPrefix(s.URL, "https") + "/socket?ticket=" + ticket})
	case "files.getUploadURLExternal", "files.completeUploadExternal", "files.info":
		s.fileAPI(w, r, method, app)
	case "chat.postMessage", "chat.update":
		s.chat(w, r, method, app)
	default:
		respond.Encode(map[string]any{"ok": false, "error": "unknown_method"})
	}
}

func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	ticket := r.URL.Query().Get("ticket")
	app, ok := s.tickets[ticket]
	delete(s.tickets, ticket)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "invalid ticket", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	s.mu.Lock()
	select {
	case <-s.stopped:
		s.mu.Unlock()
		return
	default:
	}
	// Register and write hello before a post can take its recipient snapshot.
	s.connections[conn] = app
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	err = wsjson.Write(ctx, conn, map[string]string{"type": "hello"})
	cancel()
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.connections, conn); s.mu.Unlock() }()
	if err != nil {
		return
	}
	for {
		var ack Ack
		if wsjson.Read(r.Context(), conn, &ack) != nil {
			return
		}
		if ack.EnvelopeID == "" {
			continue
		}
		ack.BotID = app.BotID
		select {
		case s.acks <- ack:
		case <-s.stopped:
			return
		case <-r.Context().Done():
			return
		}
	}
}

type event struct {
	Type     string          `json:"type"`
	Subtype  string          `json:"subtype,omitempty"`
	Channel  string          `json:"channel"`
	BotID    string          `json:"bot_id"`
	User     string          `json:"user"`
	Text     string          `json:"text"`
	Blocks   json.RawMessage `json:"blocks,omitempty"`
	TS       string          `json:"ts"`
	ThreadTS string          `json:"thread_ts,omitempty"`
	Files    []fileRef       `json:"files,omitempty"`
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request, method string, app App) {
	var msg event
	respond := json.NewEncoder(w)
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&msg); err != nil || msg.Channel == "" {
		respond.Encode(map[string]any{"ok": false, "error": "invalid_arguments"})
		return
	}
	if msg.ThreadTS != "" {
		s.mu.Lock()
		gate := s.heldReplies[app.BotID]
		s.mu.Unlock()
		if gate != nil {
			select {
			case <-gate:
			case <-s.stopped:
				return
			case <-r.Context().Done():
				return
			}
		}
	}
	s.mu.Lock()
	s.next++
	seq := s.next
	ts := fmt.Sprintf("%d.%06d", time.Now().Unix()+int64(seq/1000000), seq%1000000)
	msg.Type, msg.Subtype, msg.BotID, msg.User = "message", "bot_message", app.BotID, app.UserID
	var outgoing any
	if method == "chat.update" {
		old, found := s.messages[msg.TS]
		if !found || old.Channel != msg.Channel || old.BotID != app.BotID {
			s.mu.Unlock()
			respond.Encode(map[string]any{"ok": false, "error": "message_not_found"})
			return
		}
		msg.ThreadTS = old.ThreadTS
		outgoing = map[string]any{"type": "message", "subtype": "message_changed", "channel": msg.Channel, "event_ts": ts, "ts": ts, "message": msg}
	} else {
		msg.TS = ts
		outgoing = msg
	}
	s.messages[msg.TS] = msg
	s.mu.Unlock()
	s.broadcast(r.Context(), seq, outgoing)
	respond.Encode(map[string]any{"ok": true, "channel": msg.Channel, "ts": msg.TS})
}

// DropNextText suppresses delivery of one matching broadcast to one app.
// The Web API still records the post and returns success to its author.
func (s *Server) DropNextText(app App, text string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropBot, s.dropText = app.BotID, text
	s.dropped = make(chan struct{})
	return s.dropped
}

// Redeliver sends an earlier event payload to the recipient's current socket
// using a fresh envelope ID, without creating another Web API post.
func (s *Server) Redeliver(ctx context.Context, app App, id string, payload json.RawMessage) error {
	s.mu.Lock()
	var conn *websocket.Conn
	for c, a := range s.connections {
		if a == app {
			conn = c
			break
		}
	}
	s.mu.Unlock()
	if conn == nil {
		return errors.New("app has no connected socket")
	}
	return wsjson.Write(ctx, conn, map[string]any{"type": "events_api", "envelope_id": id, "payload": payload})
}

func (s *Server) broadcast(ctx context.Context, seq int, outgoing any) {
	s.mu.Lock()
	peers := make(map[*websocket.Conn]App, len(s.connections))
	for c, a := range s.connections {
		if msg, ok := outgoing.(event); ok && a.BotID == s.dropBot && s.dropText == msg.Text {
			s.dropBot, s.dropText = "", ""
			close(s.dropped)
			continue
		}
		peers[c] = a
	}
	s.mu.Unlock()

	for c, a := range peers {
		envelope := map[string]any{"type": "events_api", "envelope_id": fmt.Sprintf("%s-%d", a.BotID, seq),
			"payload": map[string]any{"type": "event_callback", "event_id": fmt.Sprintf("Ev%d", seq), "team_id": "T1", "event": outgoing}}
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		err := wsjson.Write(ctx, c, envelope)
		cancel()
		if err != nil {
			c.CloseNow()
		}
	}
}
