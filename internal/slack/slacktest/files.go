package slacktest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type fileRef struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}
type hostedFile struct {
	app                    App
	name                   string
	size                   int64
	data                   []byte
	uploaded               bool
	channel, parent, share string
}

// FileTransport sends test file URLs to the same loopback TLS server as Web API.
// It rejects every other network destination.
func FileTransport(serverURL string, base http.RoundTripper) http.RoundTripper {
	u, err := url.Parse(serverURL)
	if err != nil {
		panic(err)
	}
	return localFiles{u, base}
}

type localFiles struct {
	url  *url.URL
	base http.RoundTripper
}

func (t localFiles) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "files.slack.com" && r.URL.Scheme == "https" {
		clone := r.Clone(r.Context())
		clone.URL.Host = t.url.Host
		clone.Host = t.url.Host
		return t.base.RoundTrip(clone)
	}
	if r.URL.Host != t.url.Host {
		return nil, errors.New("unexpected non-fixture network destination")
	}
	return t.base.RoundTrip(r)
}

// FailFiles makes every "upload" or "download" of file bytes fail until it is turned off.
func (s *Server) FailFiles(direction string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failFiles = map[string]bool{direction: on}
}
func (s *Server) LoseNextCompletion() { s.mu.Lock(); defer s.mu.Unlock(); s.loseCompletion = true }
func (s *Server) FileCounts() (tickets, completions int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.files), s.completeCalls
}

func (s *Server) fileBytes(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/files/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.files[parts[1]]
	if f == nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case s.failFiles[parts[0]]:
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	case parts[0] == "upload" && r.Method == "POST" && r.Header.Get("Authorization") == "" && !f.uploaded:
		data, err := io.ReadAll(io.LimitReader(r.Body, f.size+1))
		if err != nil || int64(len(data)) != f.size {
			http.Error(w, "size", 400)
			return
		}
		f.data = data
		f.uploaded = true
	case parts[0] == "download" && r.Method == "GET" && f.channel != "":
		for _, app := range s.apps {
			if r.Header.Get("Authorization") == "Bearer "+app.BotToken {
				_, _ = w.Write(f.data)
				return
			}
		}
		http.Error(w, "auth", 403)
	default:
		http.Error(w, "invalid transfer", 400)
	}
}

func (s *Server) fileAPI(w http.ResponseWriter, r *http.Request, method string, app App) {
	out := json.NewEncoder(w)
	switch method {
	case "files.getUploadURLExternal":
		n, err := strconv.ParseInt(r.FormValue("length"), 10, 64)
		name := r.FormValue("filename")
		if err != nil || n < 0 || n > 32<<20 || name == "" {
			out.Encode(map[string]any{"ok": false, "error": "invalid_arguments"})
			return
		}
		s.mu.Lock()
		s.next++
		id := fmt.Sprintf("F%d", s.next)
		s.files[id] = &hostedFile{app: app, name: name, size: n}
		s.mu.Unlock()
		out.Encode(map[string]any{"ok": true, "file_id": id, "upload_url": "https://files.slack.com/files/upload/" + id})
	case "files.info":
		id := r.URL.Query().Get("file")
		s.mu.Lock()
		defer s.mu.Unlock()
		f := s.files[id]
		if f == nil {
			out.Encode(map[string]any{"ok": false, "error": "file_not_found"})
			return
		}
		shares := map[string]any{}
		if f.channel != "" {
			shares["private"] = map[string]any{f.channel: []any{map[string]string{"ts": f.share, "thread_ts": f.parent}}}
		}
		out.Encode(map[string]any{"ok": true, "file": map[string]any{"id": id, "name": f.name, "size": f.size, "mode": "hosted", "user": f.app.UserID,
			"bot_id": f.app.BotID, "shares": shares, "url_private_download": "https://files.slack.com/files/download/" + id}})
	case "files.completeUploadExternal":
		var q struct {
			Files   []fileRef `json:"files"`
			Channel string    `json:"channel_id"`
			Thread  string    `json:"thread_ts"`
			Comment string    `json:"initial_comment"`
		}
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Channel == "" || len(q.Files) == 0 {
			out.Encode(map[string]any{"ok": false, "error": "invalid_arguments"})
			return
		}
		s.mu.Lock()
		s.completeCalls++
		for _, ref := range q.Files {
			f := s.files[ref.ID]
			if f == nil || !f.uploaded || f.app.BotID != app.BotID || f.channel != "" {
				s.mu.Unlock()
				out.Encode(map[string]any{"ok": false, "error": "invalid_file"})
				return
			}
		}
		s.next++
		seq := s.next
		ts := fmt.Sprintf("%d.%06d", time.Now().Unix(), seq%1000000)
		for _, ref := range q.Files {
			f := s.files[ref.ID]
			f.channel, f.parent, f.share = q.Channel, q.Thread, ts
		}
		e := event{Type: "message", Subtype: "file_share", Channel: q.Channel, User: app.UserID, BotID: app.BotID, Text: q.Comment, TS: ts, ThreadTS: q.Thread, Files: q.Files}
		s.messages[ts] = e
		lost := s.loseCompletion
		s.loseCompletion = false
		s.mu.Unlock()
		s.broadcast(r.Context(), seq, e)
		if lost {
			panic(http.ErrAbortHandler)
		}
		out.Encode(map[string]any{"ok": true, "files": q.Files})
	}
}
