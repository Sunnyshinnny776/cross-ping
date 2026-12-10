package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// start and AutoStart re-exec the current binary. Route only their two worker
// entries to the real dispatcher, without running the test suite recursively.
func TestMain(m *testing.M) {
	args := os.Args[1:]
	if slices.Equal(args, []string{"slack-auto"}) || slices.Equal(args, []string{"slack", "run"}) {
		if os.Getenv("CROSS_PING_SLACK_TEST_CHILD") != "1" {
			os.Exit(0)
		}
		http.DefaultTransport = offlineSlack{}
		os.Exit(Run(context.Background(), "test", args, os.Stdin, os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

type offlineSlack struct{}

func (offlineSlack) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("Slack is offline in this test")
}

// Test cleanups run after t.Context() has been cancelled.
func stopSlackWorker(t *testing.T) {
	t.Helper()
	var diag bytes.Buffer
	rc := Run(context.Background(), "test", []string{"slack", "stop"}, strings.NewReader(""), io.Discard, &diag)
	if rc != 0 {
		t.Errorf("stop worker: %s", &diag)
	}
}

func TestSlackCommandDispatch(t *testing.T) {
	e := testenv.New(t)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"help"}, 0, "slack <start|stop|status|run>"},
		{[]string{"slack"}, 2, "Usage:"},
		{[]string{"slack", "unknown"}, 2, "Usage:"},
		{[]string{"slack", "status", "extra"}, 2, "Usage:"},
		{[]string{"slack-auto", "extra"}, 2, "Usage:"},
		{[]string{"SlAcK", "StAtUs"}, 0, "stopped"},
		{[]string{"slack", "stop"}, 0, "stopped"},
		{[]string{"slack", "start"}, 1, "enable first"},
		{[]string{"slack", "run"}, 1, "enable first"},
		{[]string{"slack-auto"}, 0, ""},
	} {
		rc, out, d := invoke(t, "", tc.args...)
		stream := out
		if tc.code != 0 {
			stream = d
		}
		if rc != tc.code || !strings.Contains(stream, tc.want) || tc.code == 0 && d != "" || tc.code != 0 && out != "" {
			t.Fatalf("%v: %d %q %q", tc.args, rc, out, d)
		}
	}
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"start", "run"} {
		if rc, _, d := invoke(t, "", "slack", verb); rc != 1 || !strings.Contains(d, "slack.json") {
			t.Fatal(verb, rc, d)
		}
	}
	for _, cfg := range []string{"", `{"enabled":false,"discovery":{"channel":"C123"},"app_token":"xapp-local","bot_token":"xoxb-local"}`} {
		if cfg != "" {
			if err := os.WriteFile(filepath.Join(e.CrossPingHome, "slack.json"), []byte(cfg), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if rc, out, d := invoke(t, "", "slack-auto"); rc != 0 || out != "" || d != "" {
			t.Fatal(rc, out, d)
		}
		if rc, out, d := invoke(t, "", "slack", "status"); rc != 0 || out != "stopped\n" || d != "" {
			t.Fatal(rc, out, d)
		}
	}
}

func TestSlackWorkerDispatch(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SLACK_TEST_CHILD", "1")
	oldTransport := http.DefaultTransport
	http.DefaultTransport = offlineSlack{}
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	cfg := `{"enabled":true,"discovery":{"channel":"C123"},"app_token":"xapp-local","bot_token":"xoxb-local"}`
	if err := os.WriteFile(filepath.Join(e.CrossPingHome, "slack.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopSlackWorker(t) })
	rc, first, d := invoke(t, "", "slack", "start")
	if rc != 0 || !strings.Contains(first, "(pid ") || d != "" {
		t.Fatal(rc, first, d)
	}
	for _, verb := range []string{"status", "start"} {
		if rc, out, d := invoke(t, "", "slack", verb); rc != 0 || out != first || d != "" {
			t.Fatal(verb, rc, out, d)
		}
	}
	if rc, out, d := invoke(t, "", "slack", "run"); rc != 1 || out != "" || !strings.Contains(d, "already running") {
		t.Fatal(rc, out, d)
	}
	for _, verb := range []string{"stop", "status", "stop"} {
		if rc, out, d := invoke(t, "", "slack", verb); rc != 0 || out != "stopped\n" || d != "" {
			t.Fatal(verb, rc, out, d)
		}
	}
}

func TestDisableSlackJournal(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	event := filepath.Join(e.StateDir, "slack-events", "staged.json")
	if err := os.MkdirAll(filepath.Dir(event), 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSON(event, map[string]string{"body": "staged text"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.CrossPingHome, "var", "slack")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// An owner that has not published status yet can still be staging an event.
	lock, ok, err := store.TryFileLock(filepath.Join(dir, "adapter.lock"))
	if err != nil || !ok {
		t.Fatal("could not obtain the worker lock", err)
	}
	defer lock.Release()
	if rc, _, _ := invoke(t, "", "disable"); rc == 0 {
		t.Fatal("disable reported successful cleanup of an owned journal")
	}
	if _, err := os.Stat(event); err != nil {
		t.Fatal("lost the active worker's event", err)
	}
	lock.Release()
	if rc, _, diag := invoke(t, "", "disable"); rc != 0 {
		t.Fatalf("retry: %s", diag)
	}
	if _, err := os.Stat(event); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal retained: %v", err)
	}
}
