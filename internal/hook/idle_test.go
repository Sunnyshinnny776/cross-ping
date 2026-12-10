package hook

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestIdleWorkerRechecksEnabledAndProcessesPartialTake(t *testing.T) {
	testenv.New(t)
	target, err := store.Upsert(store.Registration{ID: "target", Provider: "claude", Status: store.StatusIdle})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Upsert(store.Registration{ID: "subscriber", Provider: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err = store.AddIdleSubscription(target.Session, "subscriber"); err != nil {
		t.Fatal(err)
	}
	if err = notifyIdle(target.Session, func(string) ([]string, error) { t.Fatal("disabled worker consumed subscriptions"); return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if !store.HasIdleSubscriptions(target.Session) {
		t.Fatal("disabled worker lost subscription")
	}

	if err = store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	cleanupErr := errors.New("failed to remove taken file")
	err = notifyIdle(target.Session, func(id string) ([]string, error) {
		subs, takeErr := core.TakeIdleSubscriptions(id)
		return subs, errors.Join(takeErr, cleanupErr)
	})
	if !errors.Is(err, cleanupErr) {
		t.Fatalf("worker lost cleanup error: %v", err)
	}
	if err = NotifyIdle(target.Session); err != nil {
		t.Fatal(err)
	}
	claim, messages, err := store.ClaimInbox("subscriber")
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Abort()
	if len(messages) != 1 || !messages[0].From.System || messages[0].Body != core.IdleNotice(target) {
		t.Fatalf("claimed subscribers should receive exactly one notice: %+v", messages)
	}
	if store.HasIdleSubscriptions(target.Session) || store.HasIdleSubscriptions("subscriber") {
		t.Fatal("notice created a new subscription")
	}
}

func TestScheduleIdleOnlyStartsSubscribedWorker(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process fixture")
	}
	if err := startIdleWorker("idle", func() (string, error) { t.Fatal("started without a subscription"); return "", nil }); err != nil {
		t.Fatal(err)
	}
	if err := store.AddIdleSubscription("idle", "other"); err != nil {
		t.Fatal(err)
	}
	// The child cannot complete normally until the test releases it. Returning
	// before release proves the hook did not join the worker.
	t.Setenv("WORK", e.Root)
	script := testenv.Script(t, "", "worker", `
printf '%s %s' "$1" "$2" > "$WORK/started"
i=0
while [ ! -e "$WORK/release" ] && [ "$i" -lt 200 ]; do i=$((i+1)); sleep 0.05; done
: > "$WORK/done"
`)
	done := make(chan error, 1)
	go func() { done <- startIdleWorker("idle", func() (string, error) { return script, nil }) }()
	t.Cleanup(func() {
		if err := os.WriteFile(filepath.Join(e.Root, "release"), nil, 0600); err != nil {
			t.Error(err)
			return
		}
		if !testenv.Eventually(3*time.Second, func() bool { _, err := os.Stat(filepath.Join(e.Root, "done")); return err == nil }) {
			t.Error("worker did not finish on release")
		}
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop waited for worker completion")
	}
	if !testenv.Eventually(3*time.Second, func() bool {
		b, _ := os.ReadFile(filepath.Join(e.Root, "started"))
		return string(b) == "notify-idle idle"
	}) {
		t.Fatal("worker did not start with the expected argv")
	}
	if _, err := os.Stat(filepath.Join(e.Root, "done")); !os.IsNotExist(err) {
		t.Fatal("worker was already done before release", err)
	}
}
