package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// Tests in this package never reach a real codex: proc.FindCodex would fall back to the codex
// process the tests run under, so the default here is "not found" and only tests that install an
// queue fixture replace it.
func init() {
	findCodex = func(store.Session) (string, error) { return "", proc.ErrCodexNotFound }
}

// codexTarget gives B a Codex home distinct from the sender's CODEX_HOME.
func codexTarget(t *testing.T, e *testenv.Env, b store.Session) string {
	t.Helper()
	home := filepath.Join(e.Root, "codex-b")
	if _, err := store.Upsert(store.Registration{ID: b.Session, Home: home}); err != nil {
		t.Fatal(err)
	}
	return home
}

// Wake on, a live Codex recipient. The message and receipt are in the inbox before codex queue
// runs, codex queue carries only the wake prompt, and a submitted wake is not delivery: the hook's
// confirmed output is.
func TestCodexShortWake(t *testing.T) {
	e, a, b := enabled(t)
	home := codexTarget(t, e, b)
	inboxAtWake := filepath.Join(t.TempDir(), "inbox-at-wake")
	inbox := filepath.Join(e.StateDir, "inbox", b.Session)
	log := fakeCodex(t, queueFixture{Inbox: inbox, Listing: inboxAtWake, Replies: []queueReply{{Ref: "fake-7"}}})
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-secret")
	body := "run the tests BODY-MARKER"

	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: body, Summary: " run the tests "})
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary != "run the tests" || r.Status != store.Pending || !r.WakeRequested || r.WakeRef != "fake-7" || r.NoWake || r.Reason != "" ||
		r.Transport == nil || r.Transport.Kind != store.TransportInbox {
		t.Fatalf("receipt after the wake = %+v", r)
	}
	listed, _ := os.ReadFile(inboxAtWake)
	if !strings.Contains(string(listed), r.ID+".json") {
		t.Errorf("the message was not in the inbox when codex queue ran: %q", listed)
	}
	data, _ := os.ReadFile(log)
	wantArgs := "arg:queue\narg:--thread\narg:" + b.Session + "\narg:--message\narg:Cross Ping 接收提醒 · claude · " + a.NoticeName + ": run the tests\n"
	if !strings.HasPrefix(string(data), wantArgs) {
		t.Fatalf("codex arguments:\n%s", data)
	}
	for _, forbidden := range []string{"BODY-MARKER", r.ID, "[cross-ping from collaborating session]", "Cross Ping 发送提醒", UserUpdateGuidance} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("codex queue received %q", forbidden)
		}
	}
	if !strings.Contains(string(data), "home:"+home+"\n") || !strings.Contains(string(data), "slack:\n") {
		t.Errorf("CODEX_HOME must be the recipient's home and the Slack token absent: %q", data)
	}
	want := "Put in beta [" + b.Ref + "]'s inbox and asked Codex to wake it: the message is read in that turn or with the next user input. Waking doesn't mean it was read or agreed to."
	if got := Summary(r, LocalParty(b), store.StatusIdle); got != want {
		t.Errorf("summary = %q", got)
	}

	// The woken turn's hook outputs the message and confirms it: only then is it delivered.
	claim, messages, err := store.ClaimInbox(b.Session)
	if err != nil || len(messages) != 1 || messages[0].ID != r.ID || messages[0].Body != body {
		t.Fatalf("claim = %v, %v", messages, err)
	}
	if err := claim.Confirm(store.TransportPromptInject); err != nil {
		t.Fatal(err)
	}
	if got := receipt(t, r.ID); got.Status != store.Delivered || got.Transport.Kind != store.TransportPromptInject || !got.WakeRequested {
		t.Errorf("receipt after the hook confirmed = %+v", got)
	}
}

// A definite failure leaves the one inbox copy, with the reason.
func TestCodexQueueFailureFallsBack(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	fakeCodex(t, queueFixture{Replies: []queueReply{{Exit: 1, Stderr: "one\ntwo\nthree\nnope"}}})
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexQueueFailed ||
		r.Reason != "codex queue failed: two three nope" || r.Uncertain || r.NoWake || r.WakeRequested {
		t.Fatalf("receipt = %+v, %v", r, err)
	}
	if store.PendingCount(b.Session) != 1 {
		t.Errorf("exactly one inbox copy expected, found %d", store.PendingCount(b.Session))
	}
	if got := Summary(r, LocalParty(b), ""); got != "Automatic delivery unavailable (codex queue failed: two three nope); put in beta ["+b.Ref+"]'s inbox, readable via check_inbox." {
		t.Errorf("summary = %q", got)
	}

	fakeCodex(t, queueFixture{Replies: []queueReply{{Exit: 7}}})
	if r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "y"}); r.Reason != "codex queue failed: exit code 7" {
		t.Errorf("silent failure reason = %q", r.Reason)
	}
}

// A timeout leaves the one inbox copy; the body was never in the wake, so there is no duplicate to
// warn about.
func TestCodexQueueTimeout(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	fakeCodex(t, queueFixture{Replies: []queueReply{{Delay: 5 * time.Second}}})
	t.Setenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS", "0.3")
	start := time.Now()
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("the send took %v despite the 0.3 s timeout", elapsed)
	}
	if err != nil || r.Status != store.Pending || r.Uncertain || r.WakeRequested || r.ReasonCode != store.ReasonCodexQueueTimeout ||
		r.Reason != "codex queue failed: timed out" || store.PendingCount(b.Session) != 1 {
		t.Fatalf("receipt = %+v, %v", r, err)
	}
}

// wakes counts the wake requests codex received.
func wakes(t *testing.T, log string) int {
	t.Helper()
	data, _ := os.ReadFile(log)
	return strings.Count(string(data), "arg:--message\n")
}

// wakeArrives is the woken Codex turn: it claims the inbox through ClaimCodexWakeInbox and confirms.
func wakeArrives(t *testing.T, id string) (delivered []string, empty bool) {
	t.Helper()
	claim, messages, empty, err := store.ClaimCodexWakeInbox(id)
	if err != nil {
		t.Fatalf("ClaimCodexWakeInbox = %v", err)
	}
	if claim != nil {
		if err := claim.Confirm(store.TransportPromptInject); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range messages {
		delivered = append(delivered, m.ID)
	}
	return delivered, empty
}

// readManually is check_inbox or an ordinary user prompt reading the inbox before the wake turn.
func readManually(t *testing.T, id string) int {
	t.Helper()
	claim, messages, err := store.ClaimInbox(id)
	if err != nil || claim == nil {
		t.Fatalf("ClaimInbox = %v, %v", claim, err)
	}
	if err := claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	return len(messages)
}

// Sends while a wake is pending share it, also from concurrent senders; every message is still
// queued on its own and delivered exactly once.
func TestCodexWakeShared(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	log := fakeCodex(t, queueFixture{})
	var ids []string
	for index := 0; index < 3; index++ {
		r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: fmt.Sprint("message ", index)})
		if err != nil || r.Status != store.Pending {
			t.Fatalf("send %d = %+v, %v", index, r, err)
		}
		if (index == 0) != r.WakeRequested || (index > 0) != r.WakeShared {
			t.Errorf("send %d: wakeRequested %v, wakeShared %v", index, r.WakeRequested, r.WakeShared)
		}
		if index == 1 {
			want := "Put in beta [" + b.Ref + "]'s inbox; a wake of it is already pending, so the message is read in that turn or with the next user input. Waking doesn't mean it was read or agreed to."
			if got := Summary(r, LocalParty(b), store.StatusIdle); got != want {
				t.Errorf("shared summary = %q", got)
			}
		}
		ids = append(ids, r.ID)
	}
	if n := wakes(t, log); n != 1 || store.PendingCount(b.Session) != 3 {
		t.Fatalf("%d wakes for 3 sends, %d pending; want 1 and 3", n, store.PendingCount(b.Session))
	}
	if got, _ := wakeArrives(t, b.Session); len(got) != 3 {
		t.Fatalf("the wake turn delivered %d messages", len(got))
	}
	for _, id := range ids {
		if receipt(t, id).Status != store.Delivered {
			t.Errorf("%s is not delivered", id)
		}
	}

	// After the turn arrived, five concurrent senders request exactly one new wake.
	var wg sync.WaitGroup
	for index := 0; index < 5; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: fmt.Sprint("burst ", index)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := wakes(t, log); n != 2 {
		t.Errorf("%d wakes after a concurrent burst, want 2", n)
	}
	// Concurrent consumers — the wake turn and check_inbox — deliver the five exactly once.
	counts := make([]int, 4)
	for index := range counts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var claim *store.Claim
			var messages []Message
			if index == 0 {
				claim, messages, _, _ = store.ClaimCodexWakeInbox(b.Session)
			} else {
				claim, messages, _ = store.ClaimInbox(b.Session)
			}
			if claim != nil && claim.Confirm(store.TransportPromptInject) == nil {
				counts[index] = len(messages)
			}
		}()
	}
	wg.Wait()
	if total := counts[0] + counts[1] + counts[2] + counts[3]; total+store.PendingCount(b.Session) != 5 || total == 0 {
		t.Errorf("delivered %d, pending %d; want the five exactly once", total, store.PendingCount(b.Session))
	}
}

// Reading the inbox early is not the wake turn: later sends still share the pending wake, and the
// wake turn that arrives afterwards finds the rest or reports empty.
func TestCodexWakeManualReadFirst(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	log := fakeCodex(t, queueFixture{})
	send := func(body string) Receipt {
		r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	send("one")
	if readManually(t, b.Session) != 1 {
		t.Fatal("check_inbox should read the first message")
	}
	if r := send("two"); !r.WakeShared || wakes(t, log) != 1 {
		t.Errorf("after a manual read the wake is still pending: %+v, %d wakes", r, wakes(t, log))
	}
	if got, empty := wakeArrives(t, b.Session); len(got) != 1 || empty {
		t.Errorf("the wake turn = %q, empty %v", got, empty)
	}

	send("three")
	if wakes(t, log) != 2 {
		t.Fatal("a send after the wake turn should wake again")
	}
	readManually(t, b.Session)
	if got, empty := wakeArrives(t, b.Session); len(got) != 0 || !empty {
		t.Errorf("a wake turn after a manual read = %q, empty %v; want empty", got, empty)
	}
	if _, ok := store.ReadCodexWake(b.Session); ok {
		t.Error("the empty wake turn left the marker")
	}
}

// A failed or timed-out wake does not hold back the next one; nor does a wake of a session that has
// since restarted.
func TestCodexWakeRetry(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	counter := filepath.Join(t.TempDir(), "calls")
	log := fakeCodex(t, queueFixture{Counter: counter, Replies: []queueReply{{Exit: 1, Stderr: "refused"}, {Delay: 5 * time.Second}}})
	t.Setenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS", "1.5") // well above an sh start under -race
	send := func(body string) Receipt {
		r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: body})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := send("fails"); r.ReasonCode != store.ReasonCodexQueueFailed || r.WakeShared {
		t.Errorf("failed wake = %+v", r)
	}
	if r := send("times out"); r.ReasonCode != store.ReasonCodexQueueTimeout || r.WakeShared {
		t.Errorf("timed-out wake = %+v", r)
	}
	if r := send("succeeds"); !r.WakeRequested || r.WakeShared {
		t.Errorf("retried wake = %+v", r)
	}
	if r := send("shares"); !r.WakeShared || wakes(t, log) != 3 {
		t.Errorf("after an accepted wake = %+v, %d wakes", r, wakes(t, log))
	}

	// The Codex session restarts: its pending wake went with the old host, so the next send wakes.
	if _, err := store.Upsert(store.Registration{ID: b.Session, HostPID: testenv.StartHost(t, e, proc.ProviderCodex).Process.Pid}); err != nil {
		t.Fatal(err)
	}
	if r := send("after restart"); !r.WakeRequested || wakes(t, log) != 4 {
		t.Errorf("after a restart = %+v, %d wakes", r, wakes(t, log))
	}
	if store.PendingCount(b.Session) != 5 {
		t.Errorf("pending = %d, want every message queued once", store.PendingCount(b.Session))
	}
}

// A message consumed while its wake is being submitted: a manual read keeps the wake pending; the
// wake turn arriving first clears it and the late success can't bring it back; a late failure of an
// old generation can't remove a newer one.
func TestCodexWakeConsumedWhileSubmitting(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	counter := filepath.Join(t.TempDir(), "calls")
	log := fakeCodex(t, queueFixture{Counter: counter, Replies: []queueReply{{Delay: 600 * time.Millisecond}, {Delay: 600 * time.Millisecond}, {Delay: 600 * time.Millisecond, Exit: 1}}})
	submitting := func() bool {
		w, ok := store.ReadCodexWake(b.Session)
		return ok && w.State == store.WakeSubmitting && store.PendingCount(b.Session) > 0
	}
	sendAsync := func(body string) chan Receipt {
		done := make(chan Receipt, 1)
		go func() {
			r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: body})
			done <- r
		}()
		if !testenv.Eventually(3*time.Second, submitting) {
			t.Fatal("the wake never started")
		}
		return done
	}

	// 1. check_inbox reads the message while codex queue runs: the wake stays pending.
	done := sendAsync("read during submit")
	readManually(t, b.Session)
	if r := <-done; r.Status != store.Delivered || r.Transport.Kind != store.TransportCheckInbox {
		t.Errorf("receipt = %+v; the late wake result must not change a delivered receipt", r)
	}
	if w, ok := store.ReadCodexWake(b.Session); !ok || w.State != store.WakeSubmitted {
		t.Errorf("after a manual read the accepted wake should stay pending: %+v", w)
	}
	if got, empty := wakeArrives(t, b.Session); len(got) != 0 || !empty {
		t.Errorf("its wake turn = %q, %v; want empty", got, empty)
	}

	// 2. The wake turn arrives while codex queue still runs: the late success adds no marker.
	done = sendAsync("taken by the turn")
	if got, _ := wakeArrives(t, b.Session); len(got) != 1 {
		t.Fatalf("the turn delivered %q", got)
	}
	<-done
	if w, ok := store.ReadCodexWake(b.Session); ok {
		t.Errorf("a late success brought the cleared wake back: %+v", w)
	}
	if r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "next"}); r.WakeShared {
		t.Error("the next send shared a wake whose turn had already arrived")
	}
	wakeArrives(t, b.Session)

	// 3. Generation 1 is slow and fails; its turn-clearing and a newer accepted wake come first.
	os.WriteFile(counter, []byte("2\n"), 0o600) // the next call is the slow failure
	old := sendAsync("old generation")
	wakeArrives(t, b.Session)
	if r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "new generation"}); !r.WakeRequested {
		t.Fatalf("new generation = %+v", r)
	}
	newer, _ := store.ReadCodexWake(b.Session)
	if r := <-old; r.Status != store.Delivered || r.ReasonCode != "" {
		t.Errorf("old generation = %+v; its turn delivered it, and the late failure must not change that", r)
	}
	if data, _ := os.ReadFile(counter); strings.TrimSpace(string(data)) != "4" {
		t.Fatalf("codex calls = %q; the old generation's failing call should have run", data)
	}
	if w, ok := store.ReadCodexWake(b.Session); !ok || w.Generation != newer.Generation || w.State != store.WakeSubmitted {
		t.Errorf("the old generation's late failure removed the newer wake: %+v", w)
	}
	if r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "shares"}); !r.WakeShared {
		t.Error("a send should share the newer pending wake")
	}
	if n := wakes(t, log); n != 5 {
		t.Errorf("%d wake requests, want 5", n)
	}
}

// A wake result that arrives after the hook already delivered the message changes nothing.
func TestCodexLateWakeAfterDelivery(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	fakeCodex(t, queueFixture{Replies: []queueReply{{Delay: 500 * time.Millisecond, Ref: "fake-late"}}})
	done := make(chan Receipt, 1)
	go func() {
		r, _ := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
		done <- r
	}()
	if !testenv.Eventually(3*time.Second, func() bool { return store.PendingCount(b.Session) == 1 }) {
		t.Fatal("the message never reached the inbox")
	}
	claim, messages, err := store.ClaimInbox(b.Session)
	if err != nil || len(messages) != 1 {
		t.Fatalf("claim = %v, %v", messages, err)
	}
	if err := claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.Status != store.Delivered || r.Transport.Kind != store.TransportCheckInbox || r.WakeRequested {
		t.Errorf("receipt after a late wake = %+v; it must stay delivered by check_inbox", r)
	}
}

// The codex lookup is given the recipient's registration, so that it can fall back to the
// executable of that session's host.
func TestCodexQueueLooksUpForRecipient(t *testing.T) {
	_, a, b := enabled(t)
	var looked []store.Session
	previous := findCodex
	findCodex = func(target store.Session) (string, error) {
		looked = append(looked, target)
		return "", proc.ErrCodexNotFound
	}
	t.Cleanup(func() { findCodex = previous })
	if b.HostPID <= 1 || b.HostStartedAt <= 0 {
		t.Fatalf("the recipient has no verified host: %+v", b)
	}
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if err != nil || r.ReasonCode != store.ReasonCodexMissing {
		t.Fatalf("Send = %+v, %v", r, err)
	}
	if len(looked) != 1 || looked[0].Session != b.Session || looked[0].HostPID != b.HostPID || looked[0].HostStartedAt != b.HostStartedAt {
		t.Errorf("the lookup was given %+v; want the recipient %s with host %d started %d", looked, b.Session, b.HostPID, b.HostStartedAt)
	}
}

func TestCodexQueueUnavailable(t *testing.T) {
	_, a, b := enabled(t)
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexMissing || r.Reason != "codex executable not found" {
		t.Fatalf("no codex: %+v, %v", r, err)
	}
	log := fakeCodex(t, queueFixture{})
	r, err = Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "y"}) // B has no home yet
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexHomeUnknown ||
		r.Reason != "The target Codex home is unknown; send input in that session to refresh its registration." {
		t.Fatalf("no home: %+v, %v", r, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("codex must not run without the recipient's home")
	}
	if store.PendingCount(b.Session) != 2 {
		t.Errorf("both messages should be in the inbox, found %d", store.PendingCount(b.Session))
	}
}

// The recipient is re-checked before codex queue runs.
func TestCodexQueueTargetOffline(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	log := fakeCodex(t, queueFixture{})
	host, _ := os.FindProcess(b.HostPID)
	host.Kill()
	host.Wait()
	m := Message{ID: store.NewMessageID(), From: LocalParty(a), To: LocalParty(b), Body: "x", CreatedAt: now()}
	store.CreateReceipt(Receipt{ID: m.ID, From: m.From, To: m.To, CreatedAt: m.CreatedAt, Status: store.Queued})
	r, err := deliverCodex(t.Context(), m)
	if err != nil || r.Status != store.Undeliverable || r.ReasonCode != store.ReasonTargetOffline {
		t.Fatalf("receipt = %+v, %v", r, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("codex queue must not run for an offline recipient")
	}
}

// With wake off, a Codex recipient's message only waits in the inbox.
func TestCodexWakeOff(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	log := fakeCodex(t, queueFixture{})
	options := store.DefaultOptions()
	options.Wake = false
	if err := store.SetEnabled(true, options); err != nil {
		t.Fatal(err)
	}
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if err != nil || r.Status != store.Pending || !r.NoWake || r.Reason != "" || store.PendingCount(b.Session) != 1 {
		t.Fatalf("receipt = %+v, %v", r, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Error("codex queue must not run with wake off")
	}
	// With wake on, Claude queues the message for its watcher; the enqueue itself is not delivery.
	if err := store.SetEnabled(true, store.DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	if r, err := Send(SendRequest{From: LocalParty(b), To: LocalParty(a), Body: "y"}); err != nil || r.NoWake || r.Status != store.Pending {
		t.Errorf("claude recipient = %+v", r)
	}
}

// Downloaded attachments stay with the inbox copy; a wake timeout does not make the message
// undeliverable, because the files never travel through codex queue.
func TestCodexQueueAttachments(t *testing.T) {
	e, _, b := enabled(t)
	codexTarget(t, e, b)
	log := fakeCodex(t, queueFixture{Replies: []queueReply{{Delay: 5 * time.Second}}})
	t.Setenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS", "0.3")
	from := Party{Remote: true, PeerKey: "p", Name: "host/peer", Ref: "abcdef", RemoteID: strings.Repeat("c", 40), Host: "host"}
	id := "s" + strings.Repeat("1b", 20)
	r, err := Send(SendRequest{From: from, To: LocalParty(b), Body: "x", ReceivedID: id, Attachments: []string{"/tmp/a.txt"}})
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexQueueTimeout || r.DispatchingFiles {
		t.Fatalf("timeout with attachments = %+v, %v", r, err)
	}
	_, messages, _ := store.ClaimInbox(b.Session)
	if len(messages) != 1 || len(messages[0].Attachments) != 1 || messages[0].Attachments[0] != "/tmp/a.txt" {
		t.Errorf("the inbox copy should carry the attachments: %+v", messages)
	}
	if data, _ := os.ReadFile(log); strings.Contains(string(data), "/tmp/a.txt") {
		t.Error("attachment paths must not reach codex queue")
	}
}

// A configured codex path that does not exist is a missing codex, through the real
// proc.FindCodexFor; a file that exists but cannot run is a failed queue call.
func TestCodexQueueMissingConfiguredPath(t *testing.T) {
	e, a, b := enabled(t)
	previous := findCodex
	findCodex = func(target store.Session) (string, error) { // safe: a configured path is returned without falling back to a host
		return proc.FindCodexFor(target.HostPID, target.HostStartedAt)
	}
	t.Cleanup(func() { findCodex = previous })
	missing := filepath.Join(e.Root, "absent", "codex")
	t.Setenv("CROSS_PING_CODEX_BIN", missing)

	// Unknown home too: a missing codex is reported first, as with no codex at all.
	r, err := Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "x"})
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexMissing || r.Reason != "codex executable not found" {
		t.Fatalf("missing codex, unknown home: %+v, %v", r, err)
	}
	codexTarget(t, e, b)
	r, err = Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "y"})
	if err != nil || r.Status != store.Pending || r.ReasonCode != store.ReasonCodexMissing || r.Uncertain {
		t.Fatalf("missing codex, known home: %+v, %v", r, err)
	}

	if got := store.PendingCount(b.Session); got != 2 {
		t.Fatalf("missing executable: %d messages pending, want 2", got)
	}
	if runtime.GOOS == "windows" {
		return // The remaining assertion requires POSIX execute bits.
	}

	notExecutable := filepath.Join(e.Root, "codex-not-executable")
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_CODEX_BIN", notExecutable)
	r, err = Send(SendRequest{From: LocalParty(a), To: LocalParty(b), Body: "z"})
	if err != nil || r.ReasonCode != store.ReasonCodexQueueFailed || r.Reason != "codex queue failed: spawn failed" {
		t.Errorf("existing but not executable: %+v, %v", r, err)
	}
	if store.PendingCount(b.Session) != 3 {
		t.Errorf("all three messages should fall back to the inbox, found %d", store.PendingCount(b.Session))
	}
}

// Where environment names are case-insensitive (Windows), the Slack tokens and the sender's
// CODEX_HOME are removed whatever their case, and the recipient's home is the only one.
func TestQueueEnvironmentFoldsNames(t *testing.T) {
	saved := envNamesFold
	t.Cleanup(func() { envNamesFold = saved })
	envNamesFold = true
	t.Setenv("Slack_Bot_Token", "xoxb-secret")
	t.Setenv("slack_app_token", "xapp-secret")
	t.Setenv("Codex_Home", "/sender-home")
	homes := 0
	for _, entry := range queueEnvironment("/recipient-home") {
		name, value, _ := strings.Cut(entry, "=")
		if strings.Contains(value, "secret") {
			t.Errorf("a Slack token reached codex: %s", name)
		}
		if strings.EqualFold(name, "CODEX_HOME") {
			homes++
			if entry != "CODEX_HOME=/recipient-home" {
				t.Errorf("codex home entry %q", entry)
			}
		}
	}
	if homes != 1 {
		t.Errorf("%d CODEX_HOME entries, want 1", homes)
	}
}
