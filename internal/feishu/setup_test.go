package feishu

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/channelsetup"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu/feishutest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func setupForm(t *testing.T, answers ...string) *channelsetup.Form {
	var out strings.Builder
	t.Cleanup(func() {
		if strings.Contains(out.String(), "sentinel") {
			t.Error("credential disclosed")
		}
	})
	return &channelsetup.Form{Out: &out, Read: func(prompt string, hidden bool) (string, error) {
		out.WriteString(prompt)
		if len(answers) == 0 {
			return "", io.EOF
		}
		s := answers[0]
		answers = answers[1:]
		if strings.Contains(s, "sentinel") && !hidden {
			t.Fatal("visible credential input")
		}
		return s, nil
	}}
}

func TestSetupFeishuKnownIDs(t *testing.T) {
	testenv.New(t)
	t.Setenv("FEISHU_APP_SECRET", "sentinel")
	var c config
	f := setupForm(t, "cli_sentinel", "", "laptop", "oc_group", "ou_peer", "server", "", "y")
	if err := editConfig(t.Context(), f, &c); err != nil || c.AppSecret != "" || !c.Enabled || c.Peers[0].Host != "server" {
		t.Fatal("manual setup", err)
	}
	f = setupForm(t, "", "", "", "", "", "y", "", "/clear", "", "")
	if err := editConfig(t.Context(), f, &c); err != nil || c.Peers[0].Host != "" || c.Peers[0].OpenID != "ou_peer" {
		t.Fatal("clear alias", err)
	}
	f = setupForm(t, "cli_new", "", "", "", "y", "ou_other", "", "", "")
	if err := editConfig(t.Context(), f, &c); err != nil || len(c.Peers) != 1 || c.Peers[0].OpenID != "ou_other" {
		t.Fatal("new app retained old IDs", err)
	}
	f = setupForm(t, "", "", "", "", "", "", "y", "ou_other", "duplicate", "", "")
	if err := editConfig(t.Context(), f, &c); err == nil || err == io.EOF {
		t.Fatal("duplicate accepted", err)
	}
}

func TestSetupFeishuDiscoveryCandidate(t *testing.T) {
	testenv.New(t)
	for _, tc := range []struct {
		group, sender, first, second string
		want                         bool
	}{
		{"oc_1", "user", "ou_peer", "ou_self", true},
		{"oc_2", "user", "ou_self", "ou_peer", false},
		{"oc_1", "bot", "ou_self", "ou_peer", false},
		{"oc_1", "user", "ou_other", "ou_peer", false},
		{"oc_1", "user", "ou_self", "ou_self", false},
		{"oc_1", "user", "ou_self", "bad", false},
	} {
		found := false
		d := &discoverer{out: io.Discard, chat: "oc_1", found: func(chat, id, name string) {
			found = true
			if chat != "oc_1" || id != "ou_peer" || strings.Contains(name, "\x1b") {
				t.Error("unsafe or wrong peer")
			}
		}}
		d.Connected(t.Context(), "ou_self", "")
		b := testEvent(func(e, m map[string]any) {
			m["chat_id"] = tc.group
			e["event"].(map[string]any)["sender"].(map[string]any)["sender_type"] = tc.sender
			mention := func(id string) any {
				return map[string]any{"id": map[string]string{"open_id": id}, "name": "bot\x1b[2J"}
			}
			m["mentions"] = []any{mention(tc.first), mention(tc.second)}
		})
		if err := d.Stage(t.Context(), b); err != nil || found != tc.want {
			t.Fatalf("candidate %+v found=%v", tc, found)
		}
	}
}

func TestSetupDiscoveryFailureLeavesNoConfig(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	lock, ok, err := store.TryFileLock(filepath.Join(l.dir, "adapter.lock"))
	if err != nil || !ok {
		t.Fatal(err)
	}
	server := feishutest.New(t)
	app := server.AddApp()
	f := setupForm(t)
	_, _, err = discoverPeer(t.Context(), l, testClient(server, app), f, "")
	lock.Release()
	if !errors.Is(err, errDiscoverRunning) || server.Endpoints(app) != 0 {
		t.Fatal("shared worker connection", err)
	}
	app.Secret = "sentinel"
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, _, err = discoverPeer(ctx, l, testClient(server, app), f, "")
	if err == nil || strings.Contains(err.Error(), "sentinel") || ctx.Err() != nil {
		t.Fatal("credential rejection", err)
	}
	if _, err := os.Stat(filepath.Join(l.home, "feishu.json")); !os.IsNotExist(err) {
		t.Fatal("partial config")
	}
	if st, err := l.status(t.Context()); err != nil || st.Phase != "stopped" {
		t.Fatal("lock not released", err)
	}
}

func TestOfflineDiscoveryCanBeCancelled(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	offline := NewClient("https://feishu.invalid", "cli_sentinel", "sentinel", failingTransport{})
	_, _, err := discoverPeer(ctx, l, offline, setupForm(t), "")
	if err == nil || strings.Contains(err.Error(), "sentinel") || ctx.Err() == nil {
		t.Fatal("offline discovery did not cancel safely", err)
	}
	if _, err := os.Stat(filepath.Join(l.home, "feishu.json")); !os.IsNotExist(err) {
		t.Fatal("partial config")
	}
}
