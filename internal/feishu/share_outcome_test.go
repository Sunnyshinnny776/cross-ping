//go:build darwin || linux

package feishu

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/retry"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// scripted answers Feishu calls from memory. answer decides what happens to the n-th post:
// "refused", "lost" (posted, but the answer never arrives) or "".
type scripted struct {
	posts  int
	upload func() // runs during each upload
	answer func(post int) string
}

func (s *scripted) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	reply, status := `{"code":0,"data":{"file_key":"file_v3_1"}}`, http.StatusOK
	if strings.Contains(r.URL.Path, "/messages") {
		s.posts++
		reply = `{"code":0,"data":{"message_id":"om_` + string(rune('a'+s.posts)) + `"}}`
		switch s.answer(s.posts) {
		case "throttled":
			reply, status = `{"code":99991400,"msg":"slow down"}`, http.StatusTooManyRequests
		case "refused":
			reply = `{"code":230002,"msg":"no"}`
		case "lost":
			status = http.StatusBadGateway
		}
	} else if s.upload != nil {
		s.upload()
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader([]byte(reply))), Request: r}, nil
}

func at(post int, outcome string) func(int) string {
	return func(n int) string {
		if n == post {
			return outcome
		}
		return ""
	}
}

// "Undeliverable" tells people that it is safe to send the files again. It may be said only when
// none of them can be in the group.
func TestOnlyUnsharedFilesAreUndeliverable(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(post int) string
		passes int
		want   string
	}{
		"first file refused":              {func(int) string { return "refused" }, 1, store.Undeliverable},
		"second file refused":             {at(2, "refused"), 1, store.Unconfirmed},
		"files posted, hand-over refused": {at(3, "refused"), 1, store.Unconfirmed},
		"first answer lost, then refused": {func(n int) string {
			if n == 1 {
				return "lost"
			}
			return "refused"
		}, 2, store.Unconfirmed},
		"answers lost until we give up": {func(int) string { return "lost" }, 50, store.Unconfirmed},
		"hand-over answer lost":         {at(3, "lost"), 1, store.Unconfirmed},
		"everything posted":             {func(int) string { return "" }, 1, store.Pending},
	} {
		t.Run(name, func(t *testing.T) {
			a, _, receipt := sharing(t, 2, c.answer)
			id := receipt().ID
			for pass := range c.passes {
				a.retries.Done(id)
				for i := range pass { // the failures so far, half an hour of them in the end
					a.retries.Failed(id, time.Now().Add(time.Duration(i-pass)*time.Minute))
				}
				if pass > 0 {
					a.retries.Wait(id, time.Now().Add(-time.Second), 0)
				}
				a.drainOutbox(t.Context(), time.Now())
			}
			r := receipt()
			if r.Status != c.want {
				t.Fatalf("receipt %+v, want %s", r, c.want)
			}
			if c.want == store.Unconfirmed && !strings.Contains(r.Reason, "may already be in the group") && r.Reason != interruptedReason {
				t.Fatalf("reason %q", r.Reason)
			}
		})
	}
}

// sharing sends n files to a peer and returns an adapter that answers as scripted.
func sharing(t *testing.T, n int, answer func(int) string) (*adapter, *scripted, func() store.Receipt) {
	t.Helper()
	l, local, to := outboundFixture(t)
	cwd := t.TempDir()
	if _, err := store.Upsert(store.Registration{ID: local.Session, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range n {
		names = append(names, string(rune('a'+i))+".txt")
		if err := os.WriteFile(filepath.Join(cwd, names[i]), []byte(names[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	to.AcceptsAttachments = true
	sent, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: to, Attachments: names, Summary: "files"})
	if err != nil {
		t.Fatal(err)
	}
	api := &scripted{answer: answer}
	client := NewClient("https://feishu.invalid", "cli_test1", "s", api)
	client.token, client.expires = "t", time.Now().Add(time.Hour)
	a := &adapter{worker: &worker{layout: l}, client: client, outbox: claimOutbox, config: config{AppID: "cli_test1", ChatID: "oc_test", Host: "alpha", Peers: []Peer{{OpenID: "ou_1v2"}}},
		book: &presence{peers: map[string]peerRoster{to.PeerKey: {sessions: []Advertisement{{ID: to.RemoteID}}}}}}
	return a, api, func() store.Receipt {
		t.Helper()
		r, _, err := store.ReadReceipt(sent.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
}

func always(outcome string) func(int) string { return func(int) string { return outcome } }

// However a message ends, files that may be in the group are never called undelivered or expired,
// and nothing is posted for it afterwards.
func TestEveryEndingKeepsPostedFilesUnconfirmed(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *adapter, store.Receipt){
		"switched off": func(t *testing.T, _ *adapter, _ store.Receipt) {
			if err := store.AbandonAll("cross-ping is off."); err != nil {
				t.Fatal(err)
			}
		},
		"a day old, peer unknown": func(t *testing.T, a *adapter, r store.Receipt) {
			a.book.peers = nil
			if _, _, err := core.UpdateReceipt(r.ID, func(r *core.Receipt) { r.CreatedAt -= (25 * time.Hour).Milliseconds() }); err != nil {
				t.Fatal(err)
			}
		},
		"peer left": func(_ *testing.T, a *adapter, r store.Receipt) {
			a.book.peers[r.To.PeerKey] = peerRoster{}
		},
	} {
		for _, shared := range []bool{true, false} {
			t.Run(name+map[bool]string{true: ", files posted", false: ", nothing posted"}[shared], func(t *testing.T) {
				a, api, receipt := sharing(t, 2, always(map[bool]string{true: "lost", false: "throttled"}[shared]))
				a.drainOutbox(t.Context(), time.Now())
				if r := receipt(); r.Status != store.Pending || (r.CompletingFilesAt != 0) != shared {
					t.Fatalf("after the first try: %+v", r)
				}
				end(t, a, receipt())
				a.drainOutbox(t.Context(), time.Now())
				r, posts := receipt(), api.posts
				if !store.Terminal(r.Status) || (r.Status == store.Unconfirmed) != shared {
					t.Fatalf("receipt %+v", r)
				}
				a.book.peers = map[string]peerRoster{r.To.PeerKey: {sessions: []Advertisement{{ID: r.To.RemoteID}}}}
				a.drainOutbox(t.Context(), time.Now().Add(time.Hour))
				if api.posts != posts {
					t.Fatal("posted for a message that had ended")
				}
			})
		}
	}
}

// A message that ends while its file is uploading is not posted.
func TestNoFileIsPostedAfterTheMessageEnded(t *testing.T) {
	a, api, receipt := sharing(t, 1, always(""))
	api.upload = func() {
		if err := store.AbandonAll("cross-ping is off."); err != nil {
			t.Fatal(err)
		}
	}
	a.drainOutbox(t.Context(), time.Now())
	if r := receipt(); api.posts != 0 || r.Status != store.Undeliverable {
		t.Fatalf("%d posts, receipt %+v", api.posts, r)
	}
}

// A restarted adapter continues a batch, and the posted packet takes over from the mark.
func TestRestartContinuesSharing(t *testing.T) {
	a, _, receipt := sharing(t, 2, at(1, "lost"))
	a.drainOutbox(t.Context(), time.Now())
	a.retries = retry.Schedule{}
	a.drainOutbox(t.Context(), time.Now())
	if r := receipt(); r.Status != store.Pending || r.PostedAt == 0 || r.CompletingFilesAt != 0 {
		t.Fatalf("receipt %+v", r)
	}
}

// Every posted file starts the count of failures anew.
func TestProgressIsNotFailing(t *testing.T) {
	a, _, receipt := sharing(t, 2, at(2, "lost"))
	for i := range 50 {
		a.retries.Failed(receipt().ID, time.Now().Add(time.Duration(i-100)*time.Minute))
	}
	a.drainOutbox(t.Context(), time.Now())
	if r := receipt(); r.Status != store.Pending {
		t.Fatalf("gave up although a file was just posted: %+v", r)
	}
}
