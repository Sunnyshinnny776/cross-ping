package slack_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/slack"
	"github.com/Sunnyshinnny776/cross-ping/internal/slack/slacktest"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestSocketModeRoundTrip(t *testing.T) {
	testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := slacktest.New(t)
	sender, receiver := s.AddApp(), s.AddApp()
	client := func(a slacktest.App) *slack.Client {
		return slack.NewClient(s.URL+"/api", a.AppToken, a.BotToken, s.Client().Transport)
	}
	send := client(sender)
	receive := client(receiver)
	identity, err := send.AuthTest(ctx)
	if err != nil || identity.TeamID != "T1" || identity.BotID != sender.BotID || identity.UserID != sender.UserID {
		t.Fatalf("auth.test: %+v %v", identity, err)
	}
	socketURL, err := receive.OpenConnection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.Dial(ctx, socketURL, &websocket.DialOptions{HTTPClient: s.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	var hello struct{ Type string }
	if err := wsjson.Read(ctx, conn, &hello); err != nil || hello.Type != "hello" {
		t.Fatalf("hello: %+v %v", hello, err)
	}
	s.LimitNext("chat.postMessage", 7)
	wire, err := slack.EncodePacket(receiver.UserID, slack.Packet{Type: "ack", ID: "m19", Result: "accepted"})
	if err != nil {
		t.Fatal(err)
	}
	post := slack.Post{Channel: "C123", Text: wire, Blocks: slack.PlainTextBlocks("message accepted")}
	_, err = send.PostMessage(ctx, post)
	var limited *slack.APIError
	if !errors.As(err, &limited) || limited.Status != 429 || limited.RetryAfter != 7*time.Second {
		t.Fatalf("rate limit: %v", err)
	}
	ts, err := send.PostMessage(ctx, post)
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Type       string
		EnvelopeID string `json:"envelope_id"`
		Payload    struct {
			EventID string `json:"event_id"`
			TeamID  string `json:"team_id"`
			Event   struct {
				Text, Channel, Subtype, TS string
				Blocks                     []slack.Block
				BotID                      string `json:"bot_id"`
				Message                    struct{ Text, TS string }
			}
		}
	}
	if err := wsjson.Read(ctx, conn, &frame); err != nil {
		t.Fatal(err)
	}
	e := frame.Payload.Event
	if frame.Type != "events_api" || frame.EnvelopeID == "" || frame.Payload.TeamID != identity.TeamID || e.BotID != identity.BotID || e.TS != ts || e.Channel != post.Channel || len(e.Blocks) != 1 || e.Blocks[0].Text.Text != "message accepted" {
		t.Fatalf("unexpected event: %+v", frame)
	}
	packet, err := slack.DecodePacket(receiver.UserID, e.Text)
	if err != nil || packet.ID != "m19" || packet.Result != "accepted" {
		t.Fatalf("packet: %+v %v", packet, err)
	}
	if err := wsjson.Write(ctx, conn, map[string]string{"envelope_id": frame.EnvelopeID}); err != nil {
		t.Fatal(err)
	}
	select {
	case ack := <-s.Acks:
		if ack.EnvelopeID != frame.EnvelopeID || ack.BotID != receiver.BotID {
			t.Fatalf("wrong ACK: %+v", ack)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	firstEventID := frame.Payload.EventID
	at := int64(1)
	if post.Text, err = slack.EncodePacket("", slack.Packet{Type: "roster", Instance: "6f1d2c3b-1111-4222-8333-944455556666", At: &at,
		Sessions: []slack.Advertisement{}, Host: "alpha"}); err != nil {
		t.Fatal(err)
	}
	updatedTS, err := send.UpdateRoster(ctx, post, ts)
	if err != nil || updatedTS != ts {
		t.Fatalf("update: %q %v", updatedTS, err)
	}
	if err := wsjson.Read(ctx, conn, &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Payload.EventID == firstEventID || frame.Payload.Event.Subtype != "message_changed" ||
		frame.Payload.Event.Message.Text != post.Text || frame.Payload.Event.Message.TS != ts {
		t.Fatalf("wrong edit: %+v", frame)
	}
	if _, err := receive.UpdateRoster(ctx, post, ts); err == nil {
		t.Fatal("updated another bot's post")
	}
	fresh, err := receive.OpenConnection(ctx)
	if err != nil || fresh == socketURL {
		t.Fatal("expected fresh connection URL")
	}
}

func TestClientFailures(t *testing.T) {
	testenv.New(t)
	for _, tt := range []struct {
		name, reply, token string
		status             int
		wantCode           string
	}{
		{"rejected", `{"ok":false,"error":"channel_not_found"}`, "xoxb-secret", 200, "channel_not_found"},
		{"http failure", "xoxb-secret", "xoxb-secret", 503, "HTTP 503"},
		{"malformed limit", "", "xoxb-secret", 429, "ratelimited"},
		{"unsafe error", `{"ok":false,"error":"xoxb-secret"}`, "xoxb-secret", 200, "invalid_response"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/chat.postMessage" || r.Header.Get("Authorization") != "Bearer "+tt.token {
					t.Error("wrong request target or authentication")
				}
				var fields map[string]any
				if json.NewDecoder(r.Body).Decode(&fields) != nil || fields["unfurl_links"] != false || fields["unfurl_media"] != false || fields["thread_ts"] != "1.000001" {
					t.Errorf("invalid post fields: %v", fields)
				}
				w.Header().Set("Retry-After", "bad")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.reply))
			}))
			defer s.Close()
			c := slack.NewClient(s.URL, "xapp-secret", tt.token, s.Client().Transport)
			_, err := c.PostMessage(t.Context(), slack.Post{Channel: "C1", Text: "private", ThreadTS: "1.000001"})
			var apiErr *slack.APIError
			if !errors.As(err, &apiErr) || apiErr.Code != tt.wantCode || strings.Contains(err.Error(), tt.token) {
				t.Fatalf("unexpected API error: %v", err)
			}
			if got, want := errors.Is(err, slack.ErrAmbiguous), tt.status == 503; got != want {
				t.Errorf("ambiguous = %v, want %v", got, want)
			}
			if tt.status == 429 && apiErr.RetryAfter != time.Second {
				t.Errorf("unexpected fallback: %+v", apiErr)
			}
		})
	}
}

func TestConnectionAndIdentityValidation(t *testing.T) {
	testenv.New(t)
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"url":"ws://example.invalid/private-ticket","team_id":"T9","bot_id":"B1"}`))
	}))
	defer s.Close()
	c := slack.NewClient(s.URL, "xapp-secret", "xoxb-secret", s.Client().Transport)
	if _, err := c.OpenConnection(t.Context()); err == nil || strings.Contains(err.Error(), "private-ticket") {
		t.Fatalf("unsafe connection response: %v", err)
	}
	if _, err := c.AuthTest(t.Context()); err == nil {
		t.Fatal("accepted incomplete Slack identity")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.AuthTest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func TestPostBeforeRequestWrite(t *testing.T) {
	testenv.New(t)
	tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{Err: "lookup failed", Name: "slack.invalid"}
	}}
	client := slack.NewClient("https://slack.invalid/api", "xapp-test", "xoxb-test", tr)
	post := slack.Post{Channel: "C1", Text: "message"}
	_, err := client.PostMessage(t.Context(), post)
	if err == nil || errors.Is(err, slack.ErrAmbiguous) {
		t.Fatalf("DNS failure: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = client.PostMessage(ctx, post)
	if !errors.Is(err, context.Canceled) || errors.Is(err, slack.ErrAmbiguous) {
		t.Fatalf("already canceled: %v", err)
	}
}

func TestPostWithoutConfirmation(t *testing.T) {
	testenv.New(t)
	for _, mode := range []string{"timeout", "disconnect", "invalid JSON", "missing timestamp"} {
		t.Run(mode, func(t *testing.T) {
			received := make(chan struct{})
			release := make(chan struct{})
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					t.Error(err)
					return
				}
				close(received)
				switch mode {
				case "timeout":
					<-release
				case "disconnect":
					panic(http.ErrAbortHandler)
				case "invalid JSON":
					_, _ = io.WriteString(w, "{")
				case "missing timestamp":
					_, _ = io.WriteString(w, `{"ok":true}`)
				}
			}))
			defer s.Close()
			defer close(release)
			tr := s.Client().Transport.(*http.Transport).Clone()
			defer tr.CloseIdleConnections()
			tr.ResponseHeaderTimeout = 250 * time.Millisecond
			client := slack.NewClient(s.URL, "xapp-test", "xoxb-private", tr)
			_, err := client.PostMessage(t.Context(), slack.Post{Channel: "C1", Text: "private-body"})
			if !errors.Is(err, slack.ErrAmbiguous) {
				t.Fatalf("expected ambiguous outcome: %v", err)
			}
			if mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("missing timeout: %v", err)
			}
			if strings.Contains(err.Error(), "xoxb-private") || strings.Contains(err.Error(), "private-body") {
				t.Fatal("diagnostic contains private data")
			}
			select {
			case <-received:
			default:
				t.Fatal("server never received the post")
			}
		})
	}
}
