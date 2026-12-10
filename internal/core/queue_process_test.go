package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Run the current test executable as the queue command. This exercises the real
// argv, environment, cancellation and output pipes without installing a CLI.
type queueReply struct {
	Ref    string
	Delay  time.Duration
	Exit   int
	Stderr string
}

type queueFixture struct {
	Log, Counter, FailFile, Inbox, Listing string
	Replies                                []queueReply
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "queue" && os.Getenv("CROSS_PING_TEST_QUEUE") != "" {
		exit, err := runQueueFixture()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(exit)
	}
	os.Exit(m.Run())
}

func fakeCodex(t *testing.T, fixture queueFixture) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixture.Log = filepath.Join(t.TempDir(), "codex.log")
	data, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_TEST_QUEUE", string(data))
	// The race runtime's default one-second exit delay is unrelated to queue latency.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	previous := findCodex
	findCodex = func(store.Session) (string, error) { return exe, nil }
	t.Cleanup(func() { findCodex = previous })
	return fixture.Log
}

func runQueueFixture() (int, error) {
	var f queueFixture
	if err := json.Unmarshal([]byte(os.Getenv("CROSS_PING_TEST_QUEUE")), &f); err != nil {
		return 1, err
	}
	if len(os.Args) != 6 || os.Args[2] != "--thread" || os.Args[4] != "--message" {
		return 1, fmt.Errorf("unexpected queue arguments")
	}
	n := 1
	if f.Counter != "" {
		data, err := os.ReadFile(f.Counter)
		if err == nil {
			prior, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				return 1, err
			}
			n += prior
		} else if !os.IsNotExist(err) {
			return 1, err
		}
		if err := os.WriteFile(f.Counter, []byte(strconv.Itoa(n)), 0600); err != nil {
			return 1, err
		}
	}
	var record strings.Builder
	for _, arg := range os.Args[1:] {
		fmt.Fprintln(&record, "arg:"+arg)
	}
	fmt.Fprintln(&record, "home:"+os.Getenv("CODEX_HOME"))
	token := ""
	if os.Getenv("SLACK_BOT_TOKEN") != "" {
		token = "present"
	}
	fmt.Fprintln(&record, "slack:"+token)
	file, err := os.OpenFile(f.Log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return 1, err
	}
	_, err = file.WriteString(record.String())
	closeErr := file.Close()
	if err != nil {
		return 1, err
	}
	if closeErr != nil {
		return 1, closeErr
	}
	if f.Listing != "" {
		entries, err := os.ReadDir(f.Inbox)
		if err != nil {
			return 1, err
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if err := os.WriteFile(f.Listing, []byte(strings.Join(names, "\n")), 0600); err != nil {
			return 1, err
		}
	}
	if f.FailFile != "" {
		if _, err := os.Stat(f.FailFile); err == nil {
			fmt.Fprintln(os.Stderr, "boom")
			return 3, nil
		} else if !os.IsNotExist(err) {
			return 1, err
		}
	}
	reply := queueReply{Ref: "fake-" + strconv.Itoa(n)}
	if n <= len(f.Replies) {
		reply = f.Replies[n-1]
	}
	time.Sleep(reply.Delay)
	if reply.Stderr != "" {
		fmt.Fprintln(os.Stderr, reply.Stderr)
	}
	if reply.Exit == 0 {
		if reply.Ref == "" {
			reply.Ref = "fake-" + strconv.Itoa(n)
		}
		fmt.Fprintf(os.Stdout, "Queued message %s for thread %s.\n", reply.Ref, os.Args[3])
	}
	return reply.Exit, nil
}

// The queue CLI contract is independent of registry liveness and runs on hosts
// where the integration fixtures cannot start a separate provider process.
func TestNativeQueueCommand(t *testing.T) {
	e := testenv.New(t)
	target := store.Session{Session: idB, Home: e.CodexHome}
	const message = "Cross Ping · quote \" & spaces"
	t.Setenv("SLACK_BOT_TOKEN", "fixture")
	log := fakeCodex(t, queueFixture{Replies: []queueReply{{Ref: "native-ref"}}})
	result := runCodexQueue(t.Context(), target, message)
	if !result.ok || result.ref != "native-ref" {
		t.Fatalf("queue result: %+v", result)
	}
	data, err := os.ReadFile(log)
	want := "arg:queue\narg:--thread\narg:" + idB + "\narg:--message\narg:" + message + "\nhome:" + e.CodexHome + "\nslack:\n"
	if err != nil || string(data) != want {
		t.Fatalf("queue argv and environment: %q (%v)", data, err)
	}

	fakeCodex(t, queueFixture{Replies: []queueReply{{Stderr: "fixture error", Exit: 3}}})
	if got := runCodexQueue(t.Context(), target, message); got.code != store.ReasonCodexQueueFailed || got.reason != "codex queue failed: fixture error" {
		t.Fatalf("unsuccessful queue: %+v", got)
	}
	t.Setenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS", "0.3")
	fakeCodex(t, queueFixture{Replies: []queueReply{{Delay: 5 * time.Second}}})
	if got := runCodexQueue(t.Context(), target, message); got.code != store.ReasonCodexQueueTimeout {
		t.Fatalf("queue timeout: %+v", got)
	}
}
