package directory

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestCurrentMergesChannels(t *testing.T) {
	testenv.New(t)
	slackPeer := Entry{Party: core.Party{Remote: true, Host: "laptop", Name: "codex.work.cyclone", Ref: "67b3d6"}, Status: "idle"}
	feishuPeer := Entry{Party: core.Party{Remote: true, Host: "desk", Name: "claude.proj.copper", Ref: "58c9d5"}, LastHeard: 1796889939000}
	broken := errors.New("bad snapshot")
	defer func(s, f func(string, string, int64) ([]Entry, error)) { slackDirectory, feishuDirectory = s, f }(slackDirectory, feishuDirectory)
	read := func(entries []Entry, err error) func(string, string, int64) ([]Entry, error) {
		return func(string, string, int64) ([]Entry, error) { return entries, err }
	}
	for _, tc := range []struct {
		name          string
		slack, feishu func(string, string, int64) ([]Entry, error)
		want          []Entry
		wantErr       string
	}{
		{"both", read([]Entry{slackPeer}, nil), read([]Entry{feishuPeer}, nil), []Entry{slackPeer, feishuPeer}, ""},
		{"Slack broken", read(nil, broken), read([]Entry{feishuPeer}, nil), []Entry{feishuPeer}, "Slack directory unavailable: bad snapshot"},
		{"Feishu broken", read([]Entry{slackPeer}, nil), read(nil, broken), []Entry{slackPeer}, "Feishu directory unavailable: bad snapshot"},
	} {
		slackDirectory, feishuDirectory = tc.slack, tc.feishu
		got, err := Current()
		if len(got) != len(tc.want) || (err == nil) != (tc.wantErr == "") || err != nil && err.Error() != tc.wantErr {
			t.Fatalf("%s: %v %v", tc.name, got, err)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: %v", tc.name, got)
			}
		}
	}
}

func TestForTargetKeepsTheWorkingChannel(t *testing.T) {
	feishuPeer := Entry{Party: core.Party{Remote: true, Host: "desk", Name: "claude.proj.copper", Ref: "58c9d5"}}
	broken := errors.New("Slack directory unavailable: bad snapshot")
	read := func() ([]Entry, error) { return []Entry{feishuPeer}, broken }
	if parties, err := ForTarget("desk/claude.proj.copper [58c9d5]", read); err != nil || len(parties) != 1 {
		t.Fatal("a Slack failure blocked a Feishu recipient:", parties, err)
	}
	if _, err := ForTarget("laptop/codex.work.cyclone [67b3d6]", read); err == nil || !strings.Contains(err.Error(), "Slack directory unavailable") {
		t.Fatal("lost the reason a recipient on the broken channel cannot be found:", err)
	}
	if parties, err := ForTarget("local-name", read); parties != nil || err != nil {
		t.Fatal(parties, err)
	}
}

func TestResolveThreadDispatch(t *testing.T) {
	defer func(s, f func(string, string, string) (core.Party, error)) { slackThread, feishuThread = s, f }(slackThread, feishuThread)
	slackThread = func(_, _, parent string) (core.Party, error) { return core.Party{Name: "slack", Thread: parent}, nil }
	feishuThread = func(_, _, parent string) (core.Party, error) { return core.Party{Name: "feishu", Thread: parent}, nil }
	for parent, want := range map[string]string{"om_x100b": "feishu", "1796810739.951589": "slack"} {
		if got, err := ResolveThread("owner", "host/name [abcdef]", parent); err != nil || got.Name != want || got.Thread != parent {
			t.Fatal(parent, got, err)
		}
	}
}

func TestRowLastHeard(t *testing.T) {
	slackRow := Entry{Party: core.Party{Remote: true, Host: "laptop", Name: "codex.work.cyclone", Provider: "codex", Ref: "67b3d6"}, Status: "busy"}
	if got := Row(slackRow); got != "laptop/codex.work.cyclone [67b3d6] · codex · busy · Remote · Notice label: codex · cyclone" {
		t.Fatal("Slack row changed:", got)
	}
	now := time.Now()
	for _, tc := range []struct {
		ago  time.Duration
		want string
	}{
		{-time.Hour, "last heard just now"}, {0, "last heard just now"}, {59 * time.Second, "last heard just now"},
		{time.Minute, "last heard 1m ago"}, {59*time.Minute + 59*time.Second, "last heard 59m ago"},
		{time.Hour, "last heard 1h ago"}, {3 * time.Hour, "last heard 3h ago"}, {24*time.Hour - time.Second, "last heard 23h ago"},
		{24 * time.Hour, "last heard 1d ago"}, {3 * 24 * time.Hour, "last heard 3d ago"},
	} {
		if got := lastHeard(now.Add(-tc.ago).UnixMilli(), time.UnixMilli(now.UnixMilli())); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.ago, got, tc.want)
		}
	}
	feishuRow := Entry{Party: core.Party{Remote: true, Host: "xp-b", Name: "claude.proj.copper", Provider: "claude", Ref: "58c9d5"}, LastHeard: now.Add(-3*time.Hour - time.Minute).UnixMilli()}
	if got := Row(feishuRow); got != "xp-b/claude.proj.copper [58c9d5] · claude · last heard 3h ago · Remote · Notice label: claude · copper" {
		t.Fatal(got)
	}
}

func TestHeardNote(t *testing.T) {
	now := time.UnixMilli(1796889939000)
	to := core.Party{Remote: true, Host: "xp-b", Name: "claude.proj.copper", Ref: "58c9d5", PeerKey: "k", RemoteID: "r"}
	other := to
	other.RemoteID = "other"
	inThread := to
	inThread.Thread = "om_x100b"
	for _, tc := range []struct {
		name  string
		heard int64
		to    core.Party
		want  string
	}{
		{"exactly 15 minutes", now.Add(-15 * time.Minute).UnixMilli(), to, ""},
		{"just over 15 minutes", now.Add(-15*time.Minute).UnixMilli() - 1, to, " xp-b was last heard 15m ago."},
		{"3 hours", now.Add(-3 * time.Hour).UnixMilli(), to, " xp-b was last heard 3h ago."},
		{"Slack entry", 0, to, ""},
		{"another session", now.Add(-3 * time.Hour).UnixMilli(), other, ""},
		{"thread reply", now.Add(-3 * time.Hour).UnixMilli(), inThread, ""},
	} {
		if got := HeardNote([]Entry{{Party: to, LastHeard: tc.heard}}, tc.to, now); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := HeardNote(nil, to, now); got != "" {
		t.Error("no directory entries:", got)
	}
}
