package feishu

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// recorder answers every request with a generic success and lists the calls that arrived.
func recorder(t *testing.T) (*Client, *[]platformCall) {
	t.Helper()
	var seen []platformCall
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		path := strings.NewReplacer("om_1", "{message}", "file_v3_1", "{file}").Replace(r.URL.Path)
		seen = append(seen, platformCall{r.Method, path})
		if strings.HasSuffix(path, "{file}") {
			_, _ = w.Write([]byte("x"))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-1","expire":7200,"bot":{"open_id":"ou_1"},"data":{"URL":"wss://example.test/ws",` +
			`"message_id":"om_1","file_key":"file_v3_1","items":[{"message_id":"om_1"}]}}`))
	}))
	t.Cleanup(s.Close)
	return NewClient(s.URL, "cli_1", "secret", s.Client().Transport), &seen
}

// The list is repeated here so that a new call fails until someone has asked the question
// above platformCalls and updated both. It must also match what the code uses.
func TestPlatformCallsMatchTheCode(t *testing.T) {
	judged := []platformCall{
		{"POST", "/open-apis/auth/v3/tenant_access_token/internal"},
		{"GET", "/open-apis/bot/v3/info"},
		{"POST", "/callback/ws/endpoint"},
		{"POST", "/open-apis/im/v1/messages"},
		{"POST", "/open-apis/im/v1/messages/{message}/reply"},
		{"GET", "/open-apis/im/v1/messages/{message}"},
		{"POST", "/open-apis/im/v1/files"},
		{"GET", "/open-apis/im/v1/messages/{message}/resources/{file}"},
	}
	if !slices.Equal(platformCalls, judged) {
		t.Fatalf("platformCalls = %v, judged %v", platformCalls, judged)
	}
	c, seen := recorder(t)
	ctx := t.Context()
	run := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run(c.BotOpenID(ctx)) // requests the tenant token first
	_, _, err := c.Endpoint(ctx)
	run(nil, err)
	run(c.Send(ctx, "oc_1", "", outgoing{"text", map[string]string{"text": "x"}}, "u1"))
	run(c.Send(ctx, "oc_1", "om_1", outgoing{"post", map[string]any{}}, "u2"))
	run(c.ReadMessage(ctx, "om_1"))
	run(c.Upload(ctx, "a.txt", []byte("x")))
	run(c.SendFile(ctx, "oc_1", "om_1", "file_v3_1", "u3"))
	run(c.Download(ctx, "om_1", "file_v3_1", 1))
	order := func(x, y platformCall) int { return strings.Compare(x.method+x.path, y.method+y.path) }
	slices.SortFunc(*seen, order)
	slices.SortFunc(judged, order)
	if made := slices.Compact(*seen); !slices.Equal(made, judged) {
		t.Fatalf("calls made %v, judged %v", made, judged)
	}
}

func TestCallsOutsideTheListAreNeverSent(t *testing.T) {
	c, seen := recorder(t)
	if _, err := c.tenantToken(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	*seen = nil
	const message = "/open-apis/im/v1/messages/om_1"
	for _, call := range []platformCall{
		{"DELETE", message}, {"PUT", message}, {"PATCH", message}, {"POST", message + "/reactions"}, {"DELETE", message + "/reactions/r1"},
		{"GET", message + "/read_users"}, {"POST", message + "/forward"}, {"PATCH", message + "/urgent_app"}, {"POST", "/open-apis/im/v1/pins"},
		{"GET", "/open-apis/im/v1/messages"}, {"GET", "/open-apis/im/v1/chats"}, {"DELETE", "/open-apis/im/v1/files"},
		{"GET", "/open-apis/im/v1/messages/om_1/../../../contact/v3/users"}, {"GET", "/open-apis/im/v1/messages/om_1%2freactions"}, {"GET", message + "/"},
	} {
		for _, post := range []bool{false, true} {
			if _, err := c.authorized(t.Context(), call.method, call.path, nil, post); !errors.Is(err, errCallNotAllowed) || errors.Is(err, ErrAmbiguous) {
				t.Errorf("%v: %v", call, err)
			}
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", "https://example.test"+message, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.request(req, time.Second); !errors.Is(err, errCallNotAllowed) {
		t.Errorf("another host: %v", err)
	}
	if len(*seen) != 0 {
		t.Fatalf("refused requests reached the server: %v", *seen)
	}
}

// Every HTTP request leaves through Client.request; the WebSocket dial is the one other exit.
func TestSingleRequestExit(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// sync.Once.Do takes a function literal, which is not a request.
	request := regexp.MustCompile(`\.Do\([^f]|\.Do\(f[^u]|\.RoundTrip\(|\.PostForm\(|http\.(Get|Post|Head)\(`)
	var requests, dials []string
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
	if strings.Join(requests, " ") != "platform.go" || strings.Join(dials, " ") != "socket.go" {
		t.Fatalf("HTTP exits in %v, WebSocket dials in %v", requests, dials)
	}
}

func TestFileTransfersOutlastOrdinaryCalls(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(300 * time.Millisecond)
		if strings.Contains(r.URL.Path, "/resources/") {
			_, _ = w.Write([]byte("x"))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"bot":{"open_id":"ou_1"},"data":{"file_key":"file_v3_1"}}`))
	}))
	t.Cleanup(s.Close)
	c := NewClient(s.URL, "cli_1", "secret", s.Client().Transport)
	c.token, c.expires, c.http.Timeout = "t-1", time.Now().Add(time.Hour), 50*time.Millisecond
	if _, err := c.BotOpenID(t.Context()); err == nil {
		t.Fatal("an ordinary call ignored its timeout")
	}
	if key, err := c.Upload(t.Context(), "a.txt", []byte("x")); err != nil || key != "file_v3_1" {
		t.Fatalf("slow upload: %q %v", key, err)
	}
	if data, err := c.Download(t.Context(), "om_1", "file_v3_1", 1); err != nil || string(data) != "x" {
		t.Fatalf("slow download: %q %v", data, err)
	}
}
