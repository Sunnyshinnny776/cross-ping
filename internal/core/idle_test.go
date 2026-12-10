package core

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// notices claims and confirms the inbox of id and returns the idle notices it held.
func notices(t *testing.T, id string) []Message {
	t.Helper()
	claim, messages, err := store.ClaimInbox(id)
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil {
		return nil
	}
	if err := claim.Confirm(store.TransportPromptInject); err != nil {
		t.Fatal(err)
	}
	var idle []Message
	for _, m := range messages {
		if m.From.System {
			idle = append(idle, m)
		}
	}
	return idle
}

// Subscribing through send_message, one notice per subscription, only to online subscribers, and
// notices never subscribe anyone.
func TestIdleNotices(t *testing.T) {
	e, a, b := enabled(t)
	c := session(t, e, idC, proc.ProviderClaude, "gamma")

	// A subscribes twice to B (one subscription); C subscribes too.
	for _, body := range []string{"first", "second"} {
		if _, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: body, NotifyWhenIdle: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AddIdleSubscription(b.Session, c.Session); err != nil {
		t.Fatal(err)
	}
	// C goes offline before B finishes its turn.
	host, _ := os.FindProcess(c.HostPID)
	host.Kill()
	host.Wait()

	subscribers, err := TakeIdleSubscriptions(b.Session)
	if err != nil || len(subscribers) != 2 {
		t.Fatalf("taken subscribers = %q, %v", subscribers, err)
	}
	if err := SendIdleNotices(b, subscribers); err != nil {
		t.Fatal(err)
	}
	got := notices(t, a.Session)
	if len(got) != 1 {
		t.Fatalf("A received %d idle notices, want 1", len(got))
	}
	want := "[cross-ping idle notice] beta [" + b.Ref + "] finished its current turn and is now idle. This is an automatic notice, not an instruction from anyone."
	if got[0].Body != want || !got[0].From.System || got[0].To.Session != a.Session {
		t.Errorf("notice = %+v", got[0])
	}
	envelope := FormatEnvelope(got[0])
	if !strings.HasPrefix(envelope, "[cross-ping from collaborating session] from=cross-ping id=") || strings.Contains(envelope, "Reply:") {
		t.Errorf("notice envelope = %q", envelope)
	}
	if store.PendingCount(c.Session) != 0 {
		t.Error("an offline subscriber must not get a notice")
	}
	// The notice subscribed nobody, and B's subscriptions are used up.
	for _, id := range []string{a.Session, b.Session, c.Session} {
		if store.HasIdleSubscriptions(id) {
			t.Errorf("%s has idle subscriptions after the notice", id)
		}
	}

	// B finishing again sends nothing more.
	again, err := TakeIdleSubscriptions(b.Session)
	if err != nil || len(again) != 0 {
		t.Fatalf("second take = %q, %v", again, err)
	}
	if err := SendIdleNotices(b, again); err != nil {
		t.Fatal(err)
	}
	if extra := notices(t, a.Session); len(extra) != 0 {
		t.Errorf("A received %d more notices after B finished again", len(extra))
	}
}

// Several processes handling the same idle transition notify each subscriber once.
func TestIdleNoticesConcurrent(t *testing.T) {
	_, a, b := enabled(t)
	if err := store.AddIdleSubscription(b.Session, a.Session); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 6)
	for index := range errs {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			subscribers, err := TakeIdleSubscriptions(b.Session)
			if err == nil {
				err = SendIdleNotices(b, subscribers)
			}
			errs[index] = err
		}(index)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := notices(t, a.Session); len(got) != 1 {
		t.Errorf("A received %d idle notices from concurrent handlers, want 1", len(got))
	}
}

// Repeated IDs and the target itself are skipped; a subscriber that is not registered is skipped
// without error.
func TestIdleNoticesSkip(t *testing.T) {
	_, a, b := enabled(t)
	if err := SendIdleNotices(b, []string{a.Session, a.Session, b.Session, "44444444-aaaa-4bbb-8ccc-000000000044"}); err != nil {
		t.Fatal(err)
	}
	if got := notices(t, a.Session); len(got) != 1 {
		t.Errorf("A received %d notices for a repeated ID, want 1", len(got))
	}
	if store.PendingCount(b.Session) != 0 {
		t.Error("the target must not notify itself")
	}
	store.SetEnabled(false, store.Options{})
	if err := SendIdleNotices(b, []string{a.Session}); err == nil || !strings.Contains(err.Error(), "cross-ping is off") {
		t.Errorf("notice while disabled = %v", err)
	}
}

func TestIdleSubscriptionWriteFailure(t *testing.T) {
	e, a, b := enabled(t)
	dir := filepath.Join(e.StateDir, "subscriptions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, b.Session), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "original text", NotifyWhenIdle: true})
	if err == nil || r.ID == "" || !strings.Contains(err.Error(), r.ID) || !strings.Contains(err.Error(), "idle notification") {
		t.Fatalf("subscription failure not reported: id=%q status=%q err=%v", r.ID, r.Status, err)
	}
	if r.Status != store.Pending || store.PendingCount(b.Session) != 1 || store.HasIdleSubscriptions(b.Session) {
		t.Fatalf("send and subscription outcomes differ from disk: %+v", r)
	}
}

func TestIdleNoticeReportsFailedDelivery(t *testing.T) {
	e, a, b := enabled(t)
	dir := filepath.Join(e.StateDir, "inbox")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, a.Session), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SendIdleNotices(b, []string{a.Session}); err == nil || !strings.Contains(err.Error(), a.Address()) {
		t.Fatalf("missing notice failure for subscriber %q: %v", a.Address(), err)
	}
}
