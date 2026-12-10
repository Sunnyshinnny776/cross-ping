// Package feishutest provides a loopback TLS Feishu Open API and long-connection service
// for adapter tests. All apps share one tenant and one group. As in Feishu, an open_id is
// scoped to the app that sees it, and a bot receives only group messages that mention it.
package feishutest

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	Chat   = "oc_test"
	Tenant = "tenant1"
)

type App struct {
	ID, Secret string
	n          int
}

// OpenID is how viewer sees subject's bot.
func OpenID(viewer, subject App) string { return fmt.Sprintf("ou_%dv%d", viewer.n, subject.n) }

type message struct {
	ID, Root, Sender string
	Kind, Content    string // as posted, in the sender's view
	FileKey          string // set for a file message
	Created          int64
}

type file struct {
	owner, name string
	data        []byte
}

// MaxFile is Feishu's upload limit.
const MaxFile = 30_000_000

// Answer is the code an app returned for one delivered event.
type Answer struct {
	App, EventID string
	Code         int
}

type Server struct {
	*httptest.Server
	mu           sync.Mutex
	apps         []App
	conns        map[string][]*websocket.Conn
	messages     []*message
	uuids        map[string]*message
	answers      []Answer
	pending      map[string]delivery // frame message ID → delivery
	endpoints    map[string]int
	throttles    map[string]int
	files        map[string]*file
	uploads      int
	failUploads  int             // answer the next uploads with HTTP 500
	loseFiles    int             // store the next file messages but answer HTTP 500
	failGets     int             // answer the next downloads with HTTP 500
	noResource   map[string]bool // apps without im:resource
	corruptAll   bool            // downloads differ by one byte
	shortAll     bool            // downloads are one byte short
	seq          int
	silentPongs  bool
	split        int
	alterFrom    string
	alterTo      string
	PingInterval int
}

type delivery struct {
	app, event string
	payload    []byte
	attempts   int
}

func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{conns: map[string][]*websocket.Conn{}, uuids: map[string]*message{}, pending: map[string]delivery{},
		endpoints: map[string]int{}, throttles: map[string]int{}, files: map[string]*file{}, noResource: map[string]bool{},
		PingInterval: 1}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() {
		s.mu.Lock()
		for _, list := range s.conns {
			for _, c := range list {
				c.CloseNow()
			}
		}
		s.mu.Unlock()
		s.Server.Close()
	})
	return s
}

func (s *Server) AddApp() App {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.apps) + 1
	app := App{ID: "cli_test" + strconv.Itoa(n), Secret: "secret-" + strconv.Itoa(n), n: n}
	s.apps = append(s.apps, app)
	return app
}

// SilencePongs stops answering pings; SplitEvents sends each event in n parts.
func (s *Server) SilencePongs(on bool) { s.mu.Lock(); s.silentPongs = on; s.mu.Unlock() }
func (s *Server) SplitEvents(n int)    { s.mu.Lock(); s.split = n; s.mu.Unlock() }

// LimitNext answers the next request whose path starts with prefix with HTTP 429.
func (s *Server) LimitNext(prefix string, seconds int) {
	s.mu.Lock()
	s.throttles[prefix] = seconds
	s.mu.Unlock()
}

// FailUploads, LoseFileMessages and FailDownloads inject n transient failures. A lost
// file message is stored, as if only its response was lost.
func (s *Server) FailUploads(n int)      { s.mu.Lock(); s.failUploads = n; s.mu.Unlock() }
func (s *Server) LoseFileMessages(n int) { s.mu.Lock(); s.loseFiles = n; s.mu.Unlock() }
func (s *Server) FailDownloads(n int)    { s.mu.Lock(); s.failGets = n; s.mu.Unlock() }

// WithoutResourceScope makes app's downloads fail as Feishu does without im:resource.
func (s *Server) WithoutResourceScope(app App) {
	s.mu.Lock()
	s.noResource[app.ID] = true
	s.mu.Unlock()
}

// CorruptDownloads alters, ShortDownloads truncates every later download.
func (s *Server) CorruptDownloads() { s.mu.Lock(); s.corruptAll = true; s.mu.Unlock() }
func (s *Server) ShortDownloads()   { s.mu.Lock(); s.shortAll = true; s.mu.Unlock() }

// FileMessages counts stored file messages; Uploads counts accepted uploads.
func (s *Server) FileMessages() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.messages {
		if m.FileKey != "" {
			n++
		}
	}
	return n
}
func (s *Server) Uploads() int { s.mu.Lock(); defer s.mu.Unlock(); return s.uploads }

// Endpoints counts long-connection endpoint requests by app.
func (s *Server) Endpoints(app App) int { s.mu.Lock(); defer s.mu.Unlock(); return s.endpoints[app.ID] }

func (s *Server) Answers() []Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Answer(nil), s.answers...)
}

// Texts returns what people see of the messages under root, or of top-level ones for "".
func (s *Server) Texts(root string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var texts []string
	for _, m := range s.messages {
		if m.Root == root {
			texts = append(texts, visible(m.Kind, m.Content))
		}
	}
	return texts
}

// Disconnect closes every long connection of app.
func (s *Server) Disconnect(app App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns[app.ID] {
		c.CloseNow()
	}
	delete(s.conns, app.ID)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) appBy(id, secret string) (App, bool) {
	for _, a := range s.apps {
		if a.ID == id && (secret == "" || a.Secret == secret) {
			return a, true
		}
	}
	return App{}, false
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws" {
		s.socket(w, r)
		return
	}
	s.mu.Lock()
	for prefix, seconds := range s.throttles {
		if strings.HasPrefix(r.URL.Path, prefix) {
			delete(s.throttles, prefix)
			s.mu.Unlock()
			w.Header().Set("x-ogw-ratelimit-reset", strconv.Itoa(seconds))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
	}
	s.mu.Unlock()
	if r.URL.Path == "/open-apis/im/v1/files" || strings.Contains(r.URL.Path, "/resources/") {
		s.fileEndpoint(w, r)
		return
	}
	var body map[string]any
	if r.Method == http.MethodPost && json.NewDecoder(r.Body).Decode(&body) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	str := func(k string) string { v, _ := body[k].(string); return v }
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
		app, ok := s.appBy(str("app_id"), str("app_secret"))
		if !ok {
			reply(w, map[string]any{"code": 10014, "msg": "app secret invalid"})
			return
		}
		reply(w, map[string]any{"code": 0, "tenant_access_token": "t-" + app.ID, "expire": 7200})
	case r.URL.Path == "/callback/ws/endpoint":
		app, ok := s.appBy(str("AppID"), str("AppSecret"))
		if !ok {
			reply(w, map[string]any{"code": 514, "msg": "auth failed"})
			return
		}
		s.endpoints[app.ID]++
		u := strings.Replace(s.URL, "https://", "wss://", 1) + "/ws?app=" + app.ID + "&service_id=7&device_id=d" + strconv.Itoa(s.endpoints[app.ID])
		reply(w, map[string]any{"code": 0, "data": map[string]any{"URL": u, "ClientConfig": map[string]int{"PingInterval": s.PingInterval}}})
	default:
		app, ok := s.appBy(strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "t-"), "")
		if !ok {
			reply(w, map[string]any{"code": 99991663, "msg": "invalid token"})
			return
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			s.readMessage(w, app, strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/"))
		case r.URL.Path == "/open-apis/bot/v3/info":
			reply(w, map[string]any{"code": 0, "bot": map[string]string{"open_id": OpenID(app, app)}})
		case r.URL.Path == "/open-apis/im/v1/messages" && r.URL.Query().Get("receive_id_type") == "chat_id" && str("receive_id") == Chat:
			s.post(w, app, "", body)
		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			parent := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/"), "/reply")
			var root string
			for _, m := range s.messages {
				if m.ID == parent {
					root = m.Root
					if root == "" {
						root = m.ID
					}
				}
			}
			if root == "" || body["reply_in_thread"] != false {
				reply(w, map[string]any{"code": 230002, "msg": "bad parent"})
				return
			}
			s.post(w, app, root, body)
		default:
			http.NotFound(w, r)
		}
	}
}

var (
	atTag = regexp.MustCompile(`(?i)<at user_id="([^"]*)">.*?</at>`)
	link  = regexp.MustCompile(`https?://[^\s"<>]+`)
)

type element map[string]any

type richText struct {
	Title   string      `json:"title"`
	Content [][]element `json:"content"`
}

func parseRich(content string) (richText, bool) {
	var locales map[string]richText
	if json.Unmarshal([]byte(content), &locales) != nil || len(locales) != 1 {
		return richText{}, false
	}
	return locales["en_us"], true
}

// visible renders a posted message as people read it.
func visible(kind, content string) string {
	if kind != "post" {
		var text struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(content), &text)
		return atTag.ReplaceAllString(text.Text, "@bot")
	}
	rich, _ := parseRich(content)
	lines := []string{rich.Title}
	for _, line := range rich.Content {
		var b strings.Builder
		for _, e := range line {
			if e["tag"] == "at" {
				b.WriteString("@bot")
			}
			text, _ := e["text"].(string)
			b.WriteString(text)
		}
		lines = append(lines, b.String())
	}
	return strings.Join(lines, "\n")
}

// Deliver converts posted content to what a receiving app gets, as the real service does:
// mentions become placeholders, an <at> tag becomes a mention even inside a text element, and
// links become elements of their own. view maps a posted open_id to the receiver's.
func Deliver(kind, content string, view func(string) string) (received string, mentioned []string) {
	mention := func(id string) string {
		mentioned = append(mentioned, view(id))
		return "@_user_" + strconv.Itoa(len(mentioned))
	}
	if kind != "post" {
		var text map[string]string
		_ = json.Unmarshal([]byte(content), &text)
		// Whether a plain @_all mentions everyone is undocumented, so assume that it does.
		text["text"] = strings.NewReplacer("@_all", `<at user_id="all"></at>`, "@all", `<at user_id="all"></at>`).Replace(text["text"])
		text["text"] = atTag.ReplaceAllStringFunc(text["text"], func(tag string) string { return mention(atTag.FindStringSubmatch(tag)[1]) })
		b, _ := json.Marshal(text)
		return string(b), mentioned
	}
	rich, _ := parseRich(content)
	for i, line := range rich.Content {
		out := []element{}
		plain := func(text string) {
			for text != "" {
				at := link.FindStringIndex(text)
				if at == nil {
					out = append(out, element{"tag": "text", "text": text, "style": []string{}})
					return
				}
				if at[0] > 0 {
					out = append(out, element{"tag": "text", "text": text[:at[0]], "style": []string{}})
				}
				out = append(out, element{"tag": "a", "text": text[at[0]:at[1]], "href": text[at[0]:at[1]]})
				text = text[at[1]:]
			}
		}
		for _, e := range line {
			if e["tag"] == "at" {
				id, _ := e["user_id"].(string)
				out = append(out, element{"tag": "at", "user_id": mention(id), "user_name": "bot"})
				continue
			}
			text, _ := e["text"].(string)
			for {
				at := atTag.FindStringSubmatchIndex(text)
				if at == nil {
					break
				}
				plain(text[:at[0]])
				out = append(out, element{"tag": "at", "user_id": mention(text[at[2]:at[3]]), "user_name": "bot"})
				text = text[at[1]:]
			}
			plain(text)
		}
		rich.Content[i] = out
	}
	b, _ := json.Marshal(rich)
	return string(b), mentioned
}

func (s *Server) post(w http.ResponseWriter, sender App, root string, body map[string]any) {
	var content struct {
		FileKey string `json:"file_key"`
	}
	kind, _ := body["msg_type"].(string)
	raw, _ := body["content"].(string)
	if _, rich := parseRich(raw); kind == "post" && !rich || kind != "post" && kind != "text" && kind != "file" ||
		kind != "post" && json.Unmarshal([]byte(raw), &content) != nil {
		reply(w, map[string]any{"code": 230001, "msg": "bad content"})
		return
	}
	if f := s.files[content.FileKey]; kind == "file" && (f == nil || f.owner != sender.ID) {
		reply(w, map[string]any{"code": 230001, "msg": "bad file key"})
		return
	}
	if kind == "post" && len(raw) > 30<<10 || len(raw) > 150<<10 { // the documented limits
		reply(w, map[string]any{"code": 230025, "msg": "message too long"})
		return
	}
	uuid, _ := body["uuid"].(string)
	if m := s.uuids[sender.ID+"/"+uuid]; uuid != "" && m != nil {
		reply(w, map[string]any{"code": 0, "data": map[string]string{"message_id": m.ID, "root_id": m.Root}})
		return
	}
	s.seq++
	m := &message{ID: "om_" + strconv.Itoa(s.seq), Root: root, Kind: kind, Content: raw, Sender: sender.ID, Created: time.Now().UnixMilli()}
	s.messages = append(s.messages, m)
	if uuid != "" {
		s.uuids[sender.ID+"/"+uuid] = m
	}
	if kind == "file" {
		m.FileKey = content.FileKey // a file message mentions nobody, so no bot receives an event
		if s.loseFiles > 0 {
			s.loseFiles--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reply(w, map[string]any{"code": 0, "data": map[string]string{"message_id": m.ID, "root_id": m.Root}})
		return
	}
	reply(w, map[string]any{"code": 0, "data": map[string]string{"message_id": m.ID, "root_id": m.Root, "create_time": strconv.FormatInt(m.Created, 10)}})
	s.fanOut(m, sender, "bot")
}

// fanOut delivers m to every mentioned app, translating IDs into each receiver's view.
func (s *Server) fanOut(m *message, sender App, senderType string) {
	_, ids := Deliver(m.Kind, m.Content, func(id string) string { return id })
	for _, receiver := range s.apps {
		if !slices.Contains(ids, OpenID(sender, receiver)) {
			continue
		}
		content, views := Deliver(m.Kind, m.Content, func(id string) string {
			for _, a := range s.apps {
				if OpenID(sender, a) == id {
					return OpenID(receiver, a)
				}
			}
			return id
		})
		if m.Kind == "post" && s.alterFrom != "" && strings.Contains(content, s.alterFrom) {
			content = strings.Replace(content, s.alterFrom, s.alterTo, 1)
		}
		var mentions []map[string]any
		for k, id := range views {
			mentions = append(mentions, map[string]any{"key": "@_user_" + strconv.Itoa(k+1), "id": map[string]string{"open_id": id}, "name": "bot"})
		}
		s.deliverLocked(receiver.ID, s.eventJSON(receiver, m, content, OpenID(receiver, sender), senderType, mentions, ""))
	}
}

// AlterPosts makes Feishu deliver later rich text with from replaced by to.
func (s *Server) AlterPosts(from, to string) {
	s.mu.Lock()
	s.alterFrom, s.alterTo = from, to
	s.mu.Unlock()
}

func (s *Server) eventJSON(receiver App, m *message, content, from, senderType string, mentions []map[string]any, event string) []byte {
	if event == "" {
		s.seq++
		event = "ev" + strconv.Itoa(s.seq)
	}
	payload, _ := json.Marshal(map[string]any{
		"schema": "2.0",
		"header": map[string]string{"event_id": event, "event_type": "im.message.receive_v1", "app_id": receiver.ID, "tenant_key": Tenant},
		"event": map[string]any{
			"sender": map[string]any{"sender_id": map[string]string{"open_id": from}, "sender_type": senderType, "tenant_key": Tenant},
			"message": map[string]any{"message_id": m.ID, "root_id": m.Root, "parent_id": m.Root, "create_time": strconv.FormatInt(m.Created, 10),
				"chat_id": Chat, "chat_type": "group", "message_type": m.Kind, "content": content, "mentions": mentions},
		},
	})
	return payload
}

// PersonMentions posts a person's message that mentions each app, delivered like a bot's.
func (s *Server) PersonMentions(text string, apps ...App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range apps {
		text = `<at user_id="` + OpenID(a, a) + `"></at> ` + text
	}
	s.seq++
	content, _ := json.Marshal(map[string]string{"text": text})
	m := &message{ID: "om_" + strconv.Itoa(s.seq), Kind: "text", Content: string(content), Created: time.Now().UnixMilli()}
	s.messages = append(s.messages, m)
	for _, a := range apps {
		mentions := []map[string]any{{"key": "@_user_1", "id": map[string]string{"open_id": OpenID(a, a)}, "name": "bot"}}
		received, _ := Deliver(m.Kind, m.Content, func(id string) string { return id })
		s.deliverLocked(a.ID, s.eventJSON(a, m, received, "ou_person", "user", mentions, ""))
	}
}

// Redeliver sends every event app already received again, under the same event IDs.
func (s *Server) Redeliver(app App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.answers {
		if a.App != app.ID {
			continue
		}
		for _, d := range s.pending {
			if d.event == a.EventID {
				s.sendLocked(d)
			}
		}
	}
}

func (s *Server) deliverLocked(app string, payload []byte) {
	var e struct {
		Header struct {
			EventID string `json:"event_id"`
		} `json:"header"`
	}
	_ = json.Unmarshal(payload, &e)
	s.seq++
	d := delivery{app: app, event: e.Header.EventID, payload: payload}
	s.pending["f"+strconv.Itoa(s.seq)] = d
	s.sendLocked(d)
}

func (s *Server) sendLocked(d delivery) {
	var id string
	for k, v := range s.pending {
		if v.event == d.event && v.app == d.app {
			id = k
		}
	}
	parts := max(1, s.split)
	size := (len(d.payload) + parts - 1) / parts
	for _, c := range s.conns[d.app] {
		// Send parts in reverse order to exercise reassembly.
		var frames [][]byte
		for i := parts - 1; i >= 0; i-- {
			f := frame{service: 7, method: 1, headers: [][2]string{{"type", "event"}, {"message_id", id}, {"sum", strconv.Itoa(parts)}, {"seq", strconv.Itoa(i)}, {"trace_id", "t"}},
				payload: d.payload[min(i*size, len(d.payload)):min((i+1)*size, len(d.payload))]}
			frames = append(frames, f.marshal())
		}
		go func() {
			for _, b := range frames {
				if c.Write(context.Background(), websocket.MessageBinary, b) != nil {
					return
				}
			}
		}()
	}
}

func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.conns[app] = append(s.conns[app], c)
	s.mu.Unlock()
	defer c.CloseNow()
	for {
		_, b, err := c.Read(context.Background())
		if err != nil {
			return
		}
		f, ok := unmarshal(b)
		if !ok {
			continue
		}
		s.mu.Lock()
		switch {
		case f.method == 0 && f.header("type") == "ping" && !s.silentPongs:
			pong := frame{service: 7, headers: [][2]string{{"type", "pong"}}, payload: []byte(`{"PingInterval":` + strconv.Itoa(s.PingInterval) + `}`)}
			go c.Write(context.Background(), websocket.MessageBinary, pong.marshal())
		case f.method == 1:
			var resp struct {
				Code int `json:"code"`
			}
			_ = json.Unmarshal(f.payload, &resp)
			d, known := s.pending[f.header("message_id")]
			if known {
				s.answers = append(s.answers, Answer{app, d.event, resp.Code})
				if resp.Code != 200 && d.attempts < 3 {
					d.attempts++
					s.pending[f.header("message_id")] = d
					go func() { time.Sleep(20 * time.Millisecond); s.mu.Lock(); s.sendLocked(d); s.mu.Unlock() }()
				}
			}
		}
		s.mu.Unlock()
	}
}

// frame is an independent minimal encoder of the long-connection protobuf frame, so that
// the adapter's codec is tested against a second implementation.
type frame struct {
	service, method int
	headers         [][2]string
	payload         []byte
}

func (f frame) header(k string) string {
	for _, h := range f.headers {
		if h[0] == k {
			return h[1]
		}
	}
	return ""
}

func field(b []byte, n int, v []byte) []byte {
	b = binary.AppendUvarint(b, uint64(n<<3|2))
	return append(binary.AppendUvarint(b, uint64(len(v))), v...)
}

func (f frame) marshal() []byte {
	b := []byte{0x08, 0x00, 0x10, 0x00, 0x18}
	b = binary.AppendUvarint(b, uint64(f.service))
	b = append(b, 0x20)
	b = binary.AppendUvarint(b, uint64(f.method))
	for _, h := range f.headers {
		b = field(b, 5, field(field(nil, 1, []byte(h[0])), 2, []byte(h[1])))
	}
	b = field(field(b, 6, nil), 7, nil)
	if f.payload != nil {
		b = field(b, 8, f.payload)
	}
	return field(b, 9, nil)
}

func unmarshal(b []byte) (frame, bool) {
	var f frame
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return f, false
		}
		b = b[n:]
		if key&7 == 0 {
			v, n := binary.Uvarint(b)
			if n <= 0 {
				return f, false
			}
			b = b[n:]
			switch key >> 3 {
			case 3:
				f.service = int(v)
			case 4:
				f.method = int(v)
			}
			continue
		}
		size, n := binary.Uvarint(b)
		if key&7 != 2 || n <= 0 || size > uint64(len(b)-n) {
			return f, false
		}
		v := b[n : n+int(size)]
		b = b[n+int(size):]
		switch key >> 3 {
		case 5:
			h, rest := [2]string{}, v
			for len(rest) > 0 {
				k, m := binary.Uvarint(rest)
				l, o := binary.Uvarint(rest[m:])
				h[k>>3-1] = string(rest[m+o : m+o+int(l)])
				rest = rest[m+o+int(l):]
			}
			f.headers = append(f.headers, h)
		case 8:
			f.payload = v
		}
	}
	return f, true
}

func (s *Server) fileEndpoint(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	app, ok := s.appBy(strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "t-"), "")
	if !ok {
		reply(w, map[string]any{"code": 99991663, "msg": "invalid token"})
		return
	}
	if r.Method == http.MethodPost {
		if s.failUploads > 0 {
			s.failUploads--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := r.ParseMultipartForm(64 << 20); err != nil || r.FormValue("file_type") != "stream" {
			reply(w, map[string]any{"code": 234001, "msg": "bad upload"})
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			reply(w, map[string]any{"code": 234001, "msg": "bad upload"})
			return
		}
		data, _ := io.ReadAll(f)
		if len(data) == 0 || len(data) > MaxFile {
			reply(w, map[string]any{"code": 234006, "msg": "file size invalid"})
			return
		}
		s.seq++
		key := "file_v3_" + strconv.Itoa(s.seq)
		s.files[key] = &file{owner: app.ID, name: r.FormValue("file_name"), data: data}
		s.uploads++
		reply(w, map[string]any{"code": 0, "data": map[string]string{"file_key": key}})
		return
	}
	if s.noResource[app.ID] {
		w.WriteHeader(http.StatusBadRequest)
		reply(w, map[string]any{"code": 99991672, "msg": "Access denied. One of the following scopes is required: [im:resource]"})
		return
	}
	if s.failGets > 0 {
		s.failGets--
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
	id, key, _ := strings.Cut(rest, "/resources/")
	var found *file
	for _, m := range s.messages {
		if m.ID == id && m.FileKey != "" && s.viewKey(m.FileKey, app) == key && r.URL.Query().Get("type") == "file" {
			found = s.files[m.FileKey]
		}
	}
	if found == nil {
		w.WriteHeader(http.StatusBadRequest)
		reply(w, map[string]any{"code": 234003, "msg": "File not in msg."})
		return
	}
	data := append([]byte{}, found.data...)
	if s.corruptAll {
		data[0] ^= 0xff
	}
	if s.shortAll {
		data = data[:len(data)-1]
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

// viewKey is a file key as viewer sees it: Feishu scopes file keys to the reading app, so
// another app's key is "not in" the message for this one.
func (s *Server) viewKey(key string, viewer App) string {
	if f := s.files[key]; f != nil && f.owner == viewer.ID {
		return key
	}
	return key + "x" + strconv.Itoa(viewer.n)
}

// readMessage answers im/v1/messages/<id> with the message as app sees it.
func (s *Server) readMessage(w http.ResponseWriter, app App, id string) {
	for _, m := range s.messages {
		if m.ID != id {
			continue
		}
		body, _ := Deliver(m.Kind, m.Content, func(id string) string { return id })
		if m.FileKey != "" {
			b, _ := json.Marshal(map[string]string{"file_key": s.viewKey(m.FileKey, app)})
			body = string(b)
		}
		reply(w, map[string]any{"code": 0, "data": map[string]any{"items": []map[string]any{{
			"message_id": m.ID, "root_id": m.Root, "parent_id": m.Root, "msg_type": m.Kind, "chat_id": Chat,
			"sender": map[string]string{"id": m.Sender, "id_type": "app_id", "sender_type": "app"},
			"body":   map[string]string{"content": body},
		}}}})
		return
	}
	w.WriteHeader(http.StatusBadRequest)
	reply(w, map[string]any{"code": 230011, "msg": "message not found"})
}
