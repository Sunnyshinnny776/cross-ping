package store

import (
	"os"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestChatGPTGrantLifetime(t *testing.T) {
	testenv.New(t)
	pid := os.Getpid()
	born, ok := proc.StartTime(pid)
	if !ok {
		t.Fatal("start time unavailable")
	}
	enable := func(on bool) {
		t.Helper()
		if err := SetEnabled(on, DefaultOptions()); err != nil {
			t.Fatal(err)
		}
	}
	enable(true)
	open := func() ChatGPTGrant {
		t.Helper()
		g, err := OpenChatGPT(pid, born)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	g := open()
	if _, err := OpenChatGPT(pid, born+1); err == nil {
		t.Fatal("accepted wrong host start")
	}
	if rows, err := Online(); err != nil || len(rows) != 0 {
		t.Fatal("connection alone registered a conversation")
	}
	start := func(g ChatGPTGrant, thread string) Session {
		t.Helper()
		s, err := g.Register(thread)
		if err != nil || !Live(s) {
			t.Fatal("registration failed", err)
		}
		return s
	}
	a, b := start(g, "thread-a"), start(g, "thread-b")
	// An older directory reader needs the saved executable name to
	// recognize a live host for an unfamiliar provider.
	if argv, ok := proc.Arguments(pid); ok && (a.HostName == "" || a.HostName != proc.HostName(argv)) {
		t.Fatal("missing host name for older directory readers")
	}
	if a.Session == b.Session || a.Session != start(open(), "thread-a").Session {
		t.Fatal("thread isolation or reconnect failed")
	}
	if err := g.Revoke(); err != nil {
		t.Fatal(err)
	}
	if Live(a) || Live(b) {
		t.Fatal("revoked address still live")
	}
	if _, err := g.Register("thread-a"); err == nil {
		t.Fatal("stale grant accepted")
	}
	next := open()
	fresh := start(next, "thread-a")
	if err := g.Revoke(); err != nil || !Live(fresh) || fresh.Session == a.Session {
		t.Fatal("late revocation affected new grant")
	}
	enable(false)
	enable(true)
	if next.Current() || Live(fresh) || fresh.Session == start(open(), "thread-a").Session {
		t.Fatal("reused authorization after disable")
	}
}

func TestChatGPTConcurrentRegistration(t *testing.T) {
	testenv.New(t)
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	started, _ := proc.StartTime(pid)
	type result struct {
		session Session
		err     error
	}
	results := make(chan result, 8)
	for range 8 {
		go func() {
			g, err := OpenChatGPT(pid, started)
			if err != nil {
				results <- result{err: err}
				return
			}
			s, err := g.Register("same-thread")
			results <- result{s, err}
		}()
	}
	var address string
	for range 8 {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
			continue
		}
		if address != "" && address != r.session.Address() {
			t.Error("concurrent calls changed the address")
		}
		address = r.session.Address()
	}
	if sessions, err := Online(); err != nil || len(sessions) != 1 {
		t.Fatalf("got %d sessions, %v", len(sessions), err)
	}
	if sessions, err := ChannelOnline(); err != nil || len(sessions) != 0 {
		t.Fatalf("channel exposed %d sessions, %v", len(sessions), err)
	}
}
