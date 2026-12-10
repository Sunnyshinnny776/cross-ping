package slack

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// recorder answers every request with a generic success and counts what arrived.
func recorder(t *testing.T) (*Client, map[string]string, *int) {
	t.Helper()
	seen, total := map[string]string{}, 0
	var s *httptest.Server
	s = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		total++
		_, _ = io.Copy(io.Discard, r.Body)
		if method, ok := strings.CutPrefix(r.URL.Path, "/api/"); ok {
			seen[method] = r.Method
		} else {
			seen["files.slack.com"] += r.Method + " "
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"team_id":"T1","bot_id":"B1","user_id":"U1","url":"wss://example.test/s","ts":"1.000001",` +
			`"upload_url":"https://files.slack.com/upload","file_id":"F1","file":{"id":"F1","mode":"hosted","bot_id":"B1","size":1}}`))
	}))
	t.Cleanup(s.Close)
	c := NewClient(s.URL+"/api", "xapp-1", "xoxb-1", nil)
	base := s.Client().Transport
	c.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "files.slack.com" {
			u, _ := url.Parse(s.URL)
			r = r.Clone(r.Context())
			r.URL.Scheme, r.URL.Host, r.Host = u.Scheme, u.Host, u.Host
		}
		return base.RoundTrip(r)
	})
	return c, seen, &total
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func rosterText(t *testing.T, user string) string {
	t.Helper()
	at := int64(1)
	text, err := EncodePacket(user, Packet{Type: "roster", Instance: newUUID(), At: &at, Sessions: []Advertisement{}, Host: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// The list is repeated here so that a new call fails until someone has asked the question
// above platformCalls and updated both. It must also match what the code uses.
func TestPlatformCallsMatchTheCode(t *testing.T) {
	judged := map[string]string{"auth.test": "POST", "apps.connections.open": "POST", "chat.postMessage": "POST", "chat.update": "POST",
		"files.getUploadURLExternal": "POST", "files.completeUploadExternal": "POST", "files.info": "GET"}
	if !maps.Equal(platformCalls, judged) {
		t.Fatalf("platformCalls = %v, judged %v", platformCalls, judged)
	}
	c, seen, _ := recorder(t)
	ctx := t.Context()
	run := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run(c.AuthTest(ctx))
	run(c.OpenConnection(ctx))
	run(c.PostMessage(ctx, Post{Channel: "C1", Text: "any message"}))
	for _, user := range []string{"", "U2"} { // discovery and addressed rosters
		run(c.UpdateRoster(ctx, Post{Channel: "C1", Text: rosterText(t, user)}, "1.000001"))
	}
	run(c.upload(ctx, "a.txt", []byte("x"), func() error { return nil }))
	run(c.info(ctx, "F1", Peer{BotID: "B1", UserID: "U1"}))
	run(c.fileRequest(ctx, "https://files.slack.com/files-pri/a", false, nil))
	run(nil, c.completeFiles(ctx, []sharedID{{ID: "F1", Title: "a.txt"}}, "C1", "", "comment"))
	if seen["files.slack.com"] != "POST GET " {
		t.Fatalf("file host: %q", seen["files.slack.com"])
	}
	delete(seen, "files.slack.com")
	if !maps.Equal(seen, judged) {
		t.Fatalf("calls made %v, judged %v", seen, judged)
	}
}

func TestCallsOutsideTheListAreNeverSent(t *testing.T) {
	c, _, total := recorder(t)
	ctx := t.Context()
	for _, method := range []string{"chat.delete", "chat.deleteScheduledMessage", "chat.scheduleMessage", "reactions.add", "reactions.remove", "pins.add",
		"conversations.mark", "conversations.history", "files.delete", "files.sharedPublicURL", "users.list", "auth.test/../chat.delete", "auth.test%2f..%2fchat.delete"} {
		if _, err := c.call(ctx, method, c.botToken, url.Values{"channel": {"C1"}, "ts": {"1.000001"}}); !errors.Is(err, errCallNotAllowed) {
			t.Errorf("%s: %v", method, err)
		}
	}
	ack, err := EncodePacket("U2", Packet{Type: "ack", ID: "m1", Result: "accepted"})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"", "edited body", ack, "cross-ping/discovery/1 e30="} {
		if _, err := c.UpdateRoster(ctx, Post{Channel: "C1", Text: text}, "1.000001"); !errors.Is(err, errCallNotAllowed) || errors.Is(err, ErrAmbiguous) {
			t.Errorf("chat.update %.20q: %v", text, err)
		}
	}
	for _, r := range [][2]string{{"DELETE", "https://files.slack.com/files-pri/a"}, {"PUT", c.baseURL + "/chat.postMessage"}, {"GET", c.baseURL + "/auth.test"},
		{"POST", c.baseURL + "/files.info"}, {"POST", "https://example.test/api/chat.postMessage"}, {"GET", "https://example.test/files-pri/a"}} {
		req, err := http.NewRequestWithContext(ctx, r[0], r[1], nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.request(req, time.Second); !errors.Is(err, errCallNotAllowed) {
			t.Errorf("%v: %v", r, err)
		}
	}
	if *total != 0 {
		t.Fatalf("%d refused requests reached the server", *total)
	}
}

// Every HTTP request leaves through Client.request; the WebSocket dial is the one other exit.
func TestSingleRequestExit(t *testing.T) {
	requests, dials := exits(t)
	if strings.Join(requests, " ") != "platform.go" || strings.Join(dials, " ") != "socket.go" {
		t.Fatalf("HTTP exits in %v, WebSocket dials in %v", requests, dials)
	}
}

func exits(t *testing.T) (requests, dials []string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	request := regexp.MustCompile(`\.Do\(|\.RoundTrip\(|\.PostForm\(|http\.(Get|Post|Head)\(`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for range request.FindAll(source, -1) {
			requests = append(requests, name)
		}
		for range strings.Count(string(source), "websocket.Dial(") {
			dials = append(dials, name)
		}
	}
	return requests, dials
}
