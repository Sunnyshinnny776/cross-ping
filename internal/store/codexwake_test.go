package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func target(hostPID int, started int64) Session {
	return Session{Session: idB, HostPID: hostPID, HostStartedAt: started}
}

// One pending wake per session; results of old generations change nothing; a restarted session, a
// crashed sender, a passed deadline or an old accepted wake no longer count.
func TestCodexWakeMarker(t *testing.T) {
	e, _ := queueEnv(t)
	t0 := time.Now().UnixMilli()
	setClock(t, t0)
	host := target(4242, 1000)

	first, shared, err := BeginCodexWake(host, t0+30_000, "", "")
	if err != nil || shared || first == "" {
		t.Fatalf("first Begin = %q, %v, %v", first, shared, err)
	}
	if _, shared, _ := BeginCodexWake(host, t0+30_000, "", ""); !shared {
		t.Error("a wake being submitted by a live sender should be shared")
	}
	if err := FinishCodexWake(idB, "stale-generation", false, ""); err != nil {
		t.Fatal(err)
	}
	if w, ok := ReadCodexWake(idB); !ok || w.Generation != first || w.State != WakeSubmitting {
		t.Fatalf("a result for another generation changed the marker: %+v", w)
	}
	FinishCodexWake(idB, first, true, "ref-1")
	if w, _ := ReadCodexWake(idB); w.State != WakeSubmitted || w.Ref != "ref-1" {
		t.Errorf("accepted = %+v", w)
	}
	if _, shared, _ := BeginCodexWake(host, t0+30_000, "", ""); !shared {
		t.Error("an accepted wake should be shared until its turn arrives")
	}
	FinishCodexWake(idB, first, false, "") // a duplicate late result
	if w, _ := ReadCodexWake(idB); w.State != WakeSubmitted {
		t.Errorf("a late failure removed an accepted wake: %+v", w)
	}

	// The session restarted: the old wake is gone with its host.
	restarted := target(4343, 2000)
	second, shared, _ := BeginCodexWake(restarted, t0+30_000, "", "")
	if shared || second == "" || second == first {
		t.Fatalf("after a restart = %q, %v", second, shared)
	}
	// The submitting deadline passed (the sender hung).
	setClock(t, t0+31_000)
	third, shared, _ := BeginCodexWake(restarted, t0+90_000, "", "")
	if shared || third == second {
		t.Errorf("after the deadline = %q, %v", third, shared)
	}
	FinishCodexWake(idB, second, true, "late") // the hung sender finally returns
	if w, _ := ReadCodexWake(idB); w.Generation != third || w.State != WakeSubmitting {
		t.Errorf("a late success of an old generation replaced the new one: %+v", w)
	}

	// The sender crashed while submitting.
	dead := startHost(t, e, "codex")
	process, _ := os.FindProcess(dead)
	process.Kill()
	process.Wait()
	path, _ := codexWakeFile(idB)
	WriteJSON(path, CodexWake{Generation: "crashed", State: WakeSubmitting, HostPID: 4343, HostStartedAt: 2000,
		SenderPID: dead, SubmitBy: t0 + 600_000, CreatedAt: t0, UpdatedAt: t0})
	if generation, shared, _ := BeginCodexWake(restarted, t0+90_000, "", ""); shared || generation == "crashed" {
		t.Errorf("a crashed sender's wake was shared: %q, %v", generation, shared)
	}

	// An accepted wake whose turn never arrived stops holding back new wakes after its lifetime.
	FinishCodexWake(idB, mustWake(t).Generation, true, "")
	setClock(t, t0+31_000+submittedWakeLifetime.Milliseconds()+1)
	if _, shared, _ := BeginCodexWake(restarted, t0+999_999_999, "", ""); shared {
		t.Error("an accepted wake past its lifetime was shared")
	}
}

func mustWake(t *testing.T) CodexWake {
	t.Helper()
	w, ok := ReadCodexWake(idB)
	if !ok {
		t.Fatal("no wake marker")
	}
	return w
}

// The wake turn's claim clears the marker; empty only when the inbox was read under its lock and
// holds nothing; busy, unsettled and unreadable inboxes are errors, not empty.
func TestClaimCodexWakeInbox(t *testing.T) {
	e, a := queueEnv(t)
	host := target(a.HostPID, a.HostStartedAt)
	host.Session = a.Session

	// Empty, and the marker of the pending wake is cleared.
	BeginCodexWake(host, now()+30_000, "", "")
	claim, messages, empty, err := ClaimCodexWakeInbox(a.Session)
	if claim != nil || messages != nil || !empty || err != nil {
		t.Fatalf("empty inbox = %v, %v, %v, %v", claim, messages, empty, err)
	}
	if _, ok := ReadCodexWake(a.Session); ok {
		t.Error("the wake turn did not clear the marker")
	}

	// An ordinary claim (check_inbox, a user prompt) leaves the marker alone.
	BeginCodexWake(host, now()+30_000, "", "")
	m := queueMessage(t, []string{inboxDir, a.Session}, local(a), now(), Pending)
	ordinary, _, _ := ClaimInbox(a.Session)
	ordinary.Abort()
	if _, ok := ReadCodexWake(a.Session); !ok {
		t.Error("an ordinary claim cleared the wake marker")
	}

	// Messages: a claim the caller confirms.
	claim, messages, empty, err = ClaimCodexWakeInbox(a.Session)
	if claim == nil || len(messages) != 1 || messages[0].ID != m.ID || empty || err != nil {
		t.Fatalf("with a message = %v, %v, %v, %v", claim, messages, empty, err)
	}
	// Busy: another consumer holds the inbox.
	if c, _, empty, err := ClaimCodexWakeInbox(a.Session); c != nil || empty || !errors.Is(err, ErrInboxBusy) {
		t.Errorf("busy = %v, %v, %v", c, empty, err)
	}
	if err := claim.Confirm(TransportPromptInject); err != nil {
		t.Fatal(err)
	}
	if receiptOf(t, m.ID).Status != Delivered {
		t.Error("the confirmed message is not delivered")
	}

	// Unsettled: a message whose receipt is damaged stays for a later round.
	damaged := queueMessage(t, []string{inboxDir, a.Session}, local(a), now(), Pending)
	os.WriteFile(filepath.Join(e.StateDir, "sent", damaged.ID+".json"), []byte("{broken"), 0o600)
	if c, _, empty, err := ClaimCodexWakeInbox(a.Session); c != nil || empty || !errors.Is(err, ErrInboxUnsettled) {
		t.Errorf("unsettled = %v, %v, %v", c, empty, err)
	}

	// Unreadable: the inbox path is not a directory.
	other := "77777777-aaaa-4bbb-8ccc-000000000077"
	os.MkdirAll(filepath.Join(e.StateDir, inboxDir), 0o700)
	os.WriteFile(filepath.Join(e.StateDir, inboxDir, other), []byte("not a directory"), 0o600)
	if c, _, empty, err := ClaimCodexWakeInbox(other); c != nil || empty || err == nil {
		t.Errorf("unreadable = %v, %v, %v", c, empty, err)
	}
}

// A wake turn whose claim is aborted (the prompt hook missed its deadline) leaves its messages
// pending and claimable. The marker is already gone, so the same wake text again (check_inbox with
// wake_prompt) verifies nothing but still claims them: never empty, never unsettled.
func TestAbortedWakeTurn(t *testing.T) {
	_, a := queueEnv(t)
	host := target(a.HostPID, a.HostStartedAt)
	host.Session = a.Session
	m := queueMessage(t, []string{inboxDir, a.Session}, local(a), now(), Pending)
	const prompt = "cross-ping wake for this session"
	if _, _, err := BeginCodexWake(host, now()+30_000, m.ID, prompt); err != nil {
		t.Fatal(err)
	}
	claim, messages, turn, empty, err := ClaimCodexWakeTurn(a.Session, prompt)
	if claim == nil || len(messages) != 1 || !turn.Verified || turn.MessageID != m.ID || empty || err != nil {
		t.Fatalf("wake turn = %v, %d messages, %+v, %v, %v", claim, len(messages), turn, empty, err)
	}
	claim.Abort()
	if r := receiptOf(t, m.ID); r.Status != Pending {
		t.Errorf("receipt after Abort = %+v; want pending", r)
	}
	if PendingCount(a.Session) != 1 {
		t.Errorf("PendingCount after Abort = %d", PendingCount(a.Session))
	}
	if _, ok := ReadCodexWake(a.Session); ok {
		t.Error("the wake turn left its marker")
	}

	claim, messages, turn, empty, err = ClaimCodexWakeTurn(a.Session, prompt)
	if claim == nil || len(messages) != 1 || messages[0].ID != m.ID || turn.Verified || empty || err != nil {
		t.Fatalf("the same wake again = %v, %d messages, %+v, %v, %v", claim, len(messages), turn, empty, err)
	}
	if err := claim.Confirm(TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, m.ID); r.Status != Delivered {
		t.Errorf("receipt after the second claim = %+v; want delivered", r)
	}
}
