package store

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

const hour = int64(3600 * 1000)

// queueEnv sets up an isolated, enabled cross-ping with one live local session.
func queueEnv(t *testing.T) (*testenv.Env, Session) {
	t.Helper()
	e := testenv.New(t)
	if err := SetEnabled(true, DefaultOptions()); err != nil {
		t.Fatal(err)
	}
	s, err := Upsert(Registration{ID: idA, Provider: proc.ProviderClaude, HostPID: startHost(t, e, proc.ProviderClaude), Cwd: e.Root})
	if err != nil {
		t.Fatal(err)
	}
	return e, s
}

func local(s Session) Party {
	return Party{Session: s.Session, Name: s.Name, Ref: s.Ref, Provider: s.Provider}
}

var remoteParty = Party{Remote: true, PeerKey: "T/B/C/RB/RU", Name: "host/peer", Ref: "abcdef", Host: "host", RemoteID: strings.Repeat("a", 40)}

// queueMessage creates a receipt in status and the message file in dir (relative to the state
// directory).
func queueMessage(t *testing.T, dir []string, to Party, createdAt int64, status string) Message {
	t.Helper()
	m := Message{ID: NewMessageID(), From: Party{Session: "sender", Name: "s", Ref: "000000"}, To: to, Body: "BODY-MARKER",
		CreatedAt: createdAt, Status: Queued}
	if err := CreateReceipt(Receipt{ID: m.ID, From: m.From, To: m.To, CreatedAt: createdAt, Status: status}); err != nil {
		t.Fatal(err)
	}
	queue, err := subdir(dir...)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteJSON(filepath.Join(queue, m.ID+".json"), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func receiptOf(t *testing.T, id string) Receipt {
	t.Helper()
	r, ok, err := ReadReceipt(id)
	if err != nil || !ok {
		t.Fatalf("ReadReceipt(%s) = %v, %v", id, ok, err)
	}
	return r
}

func exists(t *testing.T, parts ...string) bool {
	t.Helper()
	root, _ := subdir()
	_, err := os.Lstat(filepath.Join(append([]string{root}, parts...)...))
	return err == nil
}

func TestClaimAndConfirm(t *testing.T) {
	_, s := queueEnv(t)
	first := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	second := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	if PendingCount(s.Session) != 2 {
		t.Fatalf("PendingCount = %d", PendingCount(s.Session))
	}
	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || claim == nil || len(messages) != 2 {
		t.Fatalf("ClaimInbox = %v, %d messages, %v", claim, len(messages), err)
	}
	if !exists(t, claimedDir, s.Session, first.ID+".json") || exists(t, inboxDir, s.Session, first.ID+".json") {
		t.Error("claim should move files from inbox to claimed")
	}
	if c, _, _ := ClaimInbox(s.Session); c != nil {
		t.Error("a second consumer must not get a claimed inbox")
	}
	claim.Abort()
	if PendingCount(s.Session) != 2 {
		t.Errorf("Abort lost messages: %d pending", PendingCount(s.Session))
	}
	claim, messages, _ = ClaimInbox(s.Session)
	if len(messages) != 2 {
		t.Fatalf("after Abort, claim returned %d messages", len(messages))
	}
	if err := claim.Confirm(TransportPromptInject); err != nil {
		t.Fatal(err)
	}
	for _, m := range []Message{first, second} {
		r := receiptOf(t, m.ID)
		if r.Status != Delivered || r.Transport == nil || r.Transport.Kind != TransportPromptInject {
			t.Errorf("receipt after confirm = %+v", r)
		}
	}
	if PendingCount(s.Session) != 0 {
		t.Errorf("PendingCount after confirm = %d", PendingCount(s.Session))
	}
	if c, m, err := ClaimInbox(s.Session); c != nil || len(m) != 0 || err != nil {
		t.Errorf("empty inbox claim = %v, %v, %v", c, m, err)
	}
	// After delivery no file in the state directory contains the body.
	root, _ := subdir()
	filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "BODY-MARKER") {
				t.Errorf("%s still contains the body", path)
			}
		}
		return nil
	})
}

// A consumer killed between claim and confirm leaves the messages for the next.
func TestClaimSurvivesCrash(t *testing.T) {
	e, s := queueEnv(t)
	m := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	helper := exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = e.Environ("STORE_HELPER=claim-and-hang", "STORE_HELPER_LOCK="+s.Session)
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, 7)
	if _, err := out.Read(buffer); err != nil || string(buffer) != "claimed" {
		t.Fatalf("helper did not claim: %q, %v", buffer, err)
	}
	helper.Process.Kill()
	helper.Wait()
	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || len(messages) != 1 || messages[0].ID != m.ID {
		t.Fatalf("claim after crash = %v, %v", messages, err)
	}
	claim.Abort()
}

func claimAndHang(id string) {
	if claim, messages, err := ClaimInbox(id); err != nil || claim == nil || len(messages) == 0 {
		fmt.Println("failed", err)
		os.Exit(1)
	}
	fmt.Print("claimed")
	time.Sleep(time.Minute)
}

func TestClaimSettles(t *testing.T) {
	_, s := queueEnv(t)
	terminal := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Undeliverable)
	old := queueMessage(t, []string{inboxDir, s.Session}, local(s), now()-25*hour, Pending)
	fresh := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || len(messages) != 1 || messages[0].ID != fresh.ID {
		t.Fatalf("claim = %v, %v", messages, err)
	}
	claim.Abort()
	if r := receiptOf(t, old.ID); r.Status != Expired {
		t.Errorf("old message receipt = %s, want expired", r.Status)
	}
	for _, m := range []Message{terminal, old} {
		if exists(t, claimedDir, s.Session, m.ID+".json") {
			t.Errorf("%s should be deleted", m.ID)
		}
	}
}

// Messages without a usable receipt.
func TestClaimWithoutReceipt(t *testing.T) {
	_, s := queueEnv(t)
	missing := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	damaged := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	sent, _ := subdir("sent")
	os.Remove(filepath.Join(sent, missing.ID+".json"))
	os.WriteFile(filepath.Join(sent, damaged.ID+".json"), []byte("{broken"), 0o600)

	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || claim != nil || len(messages) != 0 {
		t.Fatalf("claim = %v, %v, %v; want nothing deliverable", claim, messages, err)
	}
	if exists(t, claimedDir, s.Session, missing.ID+".json") {
		t.Error("a message whose receipt is missing should be deleted")
	}
	if !exists(t, claimedDir, s.Session, damaged.ID+".json") {
		t.Error("a message whose receipt is damaged should be kept for the next round")
	}
	if err := PruneReceipts(now(), nil); err != nil {
		t.Fatal(err)
	}
	if c, m, _ := ClaimInbox(s.Session); c != nil || len(m) != 0 || exists(t, claimedDir, s.Session, damaged.ID+".json") {
		t.Error("after pruning the damaged receipt, the message should be deleted")
	}

	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		unreadable := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
		file := filepath.Join(sent, unreadable.ID+".json")
		os.Chmod(file, 0o000)
		if c, m, _ := ClaimInbox(s.Session); c != nil || len(m) != 0 {
			t.Error("a message whose receipt cannot be read must not be delivered")
		}
		os.Chmod(file, 0o600)
		claim, messages, _ := ClaimInbox(s.Session)
		if len(messages) != 1 || messages[0].ID != unreadable.ID {
			t.Errorf("once readable, the message should be delivered: %v", messages)
		}
		claim.Abort()
	}
}

func TestOutbox(t *testing.T) {
	queueEnv(t)
	ready := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)
	missing := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)
	sent, _ := subdir("sent")
	os.Remove(filepath.Join(sent, missing.ID+".json"))
	claim, messages, err := ClaimOutbox()
	if err != nil || len(messages) != 1 || messages[0].ID != ready.ID {
		t.Fatalf("ClaimOutbox = %v, %v", messages, err)
	}
	if exists(t, outboxClaimedDir, missing.ID+".json") {
		t.Error("an outbox message without a receipt should be deleted")
	}
	claim.Abort()
	// The adapter drives the receipt; the next claim deletes the file once terminal.
	UpdateReceipt(ready.ID, func(r *Receipt) { r.Status = Accepted })
	if c, m, _ := ClaimOutbox(); c != nil || len(m) != 0 || exists(t, outboxClaimedDir, ready.ID+".json") {
		t.Error("an accepted outbox message should be deleted by the next claim")
	}
	// The sweep handles the outbox the same way.
	swept := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)
	os.Remove(filepath.Join(sent, swept.ID+".json"))
	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	if exists(t, outboxDir, swept.ID+".json") {
		t.Error("the sweep should delete an outbox message without a receipt")
	}
}

// Terminal receipts never change, and every update reports whether it applied.
func TestReceiptUpdates(t *testing.T) {
	testenv.New(t)
	id := NewMessageID()
	if err := CreateReceipt(Receipt{ID: id, CreatedAt: now(), Status: Pending}); err != nil {
		t.Fatal(err)
	}
	r, applied, err := UpdateReceipt(id, func(r *Receipt) { r.Status = Delivered })
	if err != nil || !applied || r.Status != Delivered || r.UpdatedAt == 0 {
		t.Fatalf("update = %+v, %v, %v", r, applied, err)
	}
	r, applied, err = UpdateReceipt(id, func(r *Receipt) { r.Status = Pending })
	if err != nil || applied || r.Status != Delivered {
		t.Errorf("update of a terminal receipt = %+v, %v, %v", r, applied, err)
	}
	if _, applied, err := UpdateReceipt(NewMessageID(), func(r *Receipt) { r.Status = Accepted }); applied || err != nil {
		t.Errorf("update of a missing receipt = %v, %v", applied, err)
	}
	other := NewMessageID()
	CreateReceipt(Receipt{ID: other, CreatedAt: now(), Status: Pending})
	if _, applied, _ := UpdateReceipt(other, func(r *Receipt) {}); applied {
		t.Error("a no-op patch should not count as applied")
	}
	sent, _ := subdir("sent")
	os.WriteFile(filepath.Join(sent, other+".json"), []byte("{"), 0o600)
	if _, applied, err := UpdateReceipt(other, func(r *Receipt) { r.Status = Accepted }); applied || !errors.Is(err, ErrReceiptDamaged) {
		t.Errorf("update of a damaged receipt = %v, %v", applied, err)
	}
	if _, _, err := UpdateReceipt("../x", func(r *Receipt) {}); err == nil {
		t.Error("an invalid id should be refused")
	}
	for _, status := range []string{Delivered, Posted, Accepted, Unconfirmed, Undeliverable, Expired} {
		if !Terminal(status) {
			t.Errorf("%s should be terminal", status)
		}
	}
	if Terminal(Queued) || Terminal(Pending) {
		t.Error("queued and pending are not terminal")
	}
}

// Settling with and without an adapter, including the 48 h boundary.
func TestSettle(t *testing.T) {
	created := int64(1_000_000_000)
	cases := []struct {
		name    string
		r       Receipt
		at      int64
		running bool
		status  string
		code    string
	}{
		{"posted, past ackBy", Receipt{Status: Pending, CreatedAt: created, PostedAt: created + 1000, AckBy: created + 181000}, created + 181000, false, Unconfirmed, ReasonNoAck},
		{"posted, before ackBy, created 30 h ago", Receipt{Status: Pending, CreatedAt: created, PostedAt: created + 23*hour, AckBy: created + 47*hour}, created + 30*hour, false, Pending, ""},
		{"posting, adapter gone", Receipt{Status: Pending, CreatedAt: created, Posting: true}, created + 1000, false, Unconfirmed, ReasonPostInterrupted},
		{"posting, adapter running, 25 h", Receipt{Status: Pending, CreatedAt: created, Posting: true}, created + 25*hour, true, Pending, ""},
		{"never posted, 25 h", Receipt{Status: Pending, CreatedAt: created}, created + 25*hour, false, Expired, ""},
		{"local, 23 h", Receipt{Status: Pending, CreatedAt: created}, created + 23*hour, false, Pending, ""},
		{"terminal", Receipt{Status: Accepted, CreatedAt: created}, created + 99*hour, false, Accepted, ""},
	}
	for _, c := range cases {
		r := c.r
		Settle(&r, c.at, c.running)
		if r.Status != c.status || r.ReasonCode != c.code {
			t.Errorf("%s: %s/%s, want %s/%s", c.name, r.Status, r.ReasonCode, c.status, c.code)
		}
	}

	// The 23:59:59 case: a message with attachments posted just before the cut-off is kept by a
	// prune at 48 h, settled after ackBy, and deleted by a later prune.
	testenv.New(t)
	id := NewMessageID()
	posted := created + 24*hour - 1000
	CreateReceipt(Receipt{ID: id, To: remoteParty, CreatedAt: created, Status: Pending, PostedAt: posted + 2000, AckBy: posted + 2000 + 24*hour})
	setClock(t, created+48*hour)
	PruneReceipts(created+48*hour, nil)
	if r := receiptOf(t, id); r.Status != Pending {
		t.Fatalf("at 48 h the receipt should still be pending: %s", r.Status)
	}
	PruneReceipts(created+48*hour+2000, nil)
	if r := receiptOf(t, id); r.Status != Unconfirmed || r.ReasonCode != ReasonNoAck {
		t.Fatalf("after ackBy: %s/%s", r.Status, r.ReasonCode)
	}
	PruneReceipts(created+48*hour+3000, nil)
	if _, ok, _ := ReadReceipt(id); ok {
		t.Error("a terminal receipt older than 48 h should be deleted")
	}
}

func TestPruneReceipts(t *testing.T) {
	testenv.New(t)
	at := now()
	keep := NewMessageID()
	CreateReceipt(Receipt{ID: keep, CreatedAt: at - 47*hour, Status: Delivered})
	old := NewMessageID()
	CreateReceipt(Receipt{ID: old, CreatedAt: at - 49*hour, Status: Delivered})
	stranded := NewMessageID()
	CreateReceipt(Receipt{ID: stranded, CreatedAt: at - 30*hour, Status: Pending})
	sent, _ := subdir("sent")
	os.WriteFile(filepath.Join(sent, "mbroken.json"), []byte("nope"), 0o600)
	var called bool
	err := PruneReceipts(at, func(now int64, hasReceipt func(string) bool) {
		called = hasReceipt(keep) && !hasReceipt(old) && now == at
	})
	if err != nil || !called {
		t.Fatalf("PruneReceipts = %v, pruner called correctly %v", err, called)
	}
	if _, ok, _ := ReadReceipt(keep); !ok {
		t.Error("a 47 h receipt should be kept")
	}
	if _, ok, _ := ReadReceipt(old); ok {
		t.Error("a 49 h terminal receipt should be deleted")
	}
	if r := receiptOf(t, stranded); r.Status != Expired {
		t.Errorf("a stranded pending receipt should expire: %s", r.Status)
	}
	if _, err := os.Stat(filepath.Join(sent, "mbroken.json")); !os.IsNotExist(err) {
		t.Error("a damaged receipt should be deleted")
	}
}

func TestEndSessionAndWatcher(t *testing.T) {
	_, s := queueEnv(t)
	m := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	if err := AddIdleSubscription(s.Session, idB); err != nil {
		t.Fatal(err)
	}
	first, err := ClaimWatcher(s.Session)
	if err != nil || !WatcherOwned(s.Session, first) {
		t.Fatalf("ClaimWatcher = %q, %v", first, err)
	}
	second, _ := ClaimWatcher(s.Session)
	if WatcherOwned(s.Session, first) || !WatcherOwned(s.Session, second) || WatcherOwned(s.Session, "") {
		t.Error("a new watcher should take over")
	}
	if err := EndSession(s.Session); err != nil {
		t.Fatal(err)
	}
	if _, ok := Read(s.Session); ok {
		t.Error("record should be removed")
	}
	if r := receiptOf(t, m.ID); r.Status != Undeliverable || r.ReasonCode != ReasonTargetEnded || r.Reason != "the target session has ended" {
		t.Errorf("receipt = %+v", r)
	}
	if exists(t, inboxDir, s.Session) || exists(t, subscriptionsDir, s.Session) || WatcherOwned(s.Session, second) {
		t.Error("inbox, subscriptions and watcher ownership should be gone")
	}
}

func TestSweep(t *testing.T) {
	_, s := queueEnv(t)
	orphan := "12121212-aaaa-4bbb-8ccc-000000000012"
	orphaned := queueMessage(t, []string{inboxDir, orphan}, Party{Session: orphan, Name: "x"}, now(), Pending)
	AddIdleSubscription(orphan, s.Session)
	expired := queueMessage(t, []string{inboxDir, s.Session}, local(s), now()-36*hour, Pending)
	fresh := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	oldOutbox := queueMessage(t, []string{outboxDir}, remoteParty, now()-25*hour, Pending)
	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, orphaned.ID); r.Status != Undeliverable {
		t.Errorf("orphan inbox receipt = %s", r.Status)
	}
	if exists(t, inboxDir, orphan) || exists(t, subscriptionsDir, orphan) {
		t.Error("the orphan's inbox and subscriptions should be removed")
	}
	if r := receiptOf(t, expired.ID); r.Status != Expired {
		t.Errorf("old message = %s, want expired", r.Status)
	}
	if r := receiptOf(t, fresh.ID); r.Status != Pending || !exists(t, inboxDir, s.Session, fresh.ID+".json") {
		t.Errorf("fresh message = %s", r.Status)
	}
	if r := receiptOf(t, oldOutbox.ID); r.Status != Expired || exists(t, outboxDir, oldOutbox.ID+".json") {
		t.Errorf("old outbox message = %s", r.Status)
	}
}

func TestSweepDebris(t *testing.T) {
	_, s := queueEnv(t)
	root, _ := subdir()
	sent, _ := subdir("sent")
	oldTmp := filepath.Join(sent, "mx.json.123.0123abcd.tmp")
	newTmp := filepath.Join(sent, "my.json.123.0123abcd.tmp")
	oldTaken := filepath.Join(root, subscriptionsDir, s.Session, "x.json.taken")
	other := filepath.Join(sent, "keep.tmp")
	os.MkdirAll(filepath.Dir(oldTaken), 0o700)
	for _, file := range []string{oldTmp, newTmp, oldTaken, other} {
		os.WriteFile(file, []byte("x"), 0o600)
	}
	past := time.Now().Add(-2 * time.Hour)
	for _, file := range []string{oldTmp, oldTaken, other} {
		os.Chtimes(file, past, past)
	}
	gone := "deaddead-aaaa-4bbb-8ccc-000000000099"
	for _, name := range []string{"inbox-" + gone, "watch-" + gone} {
		lock, _, _ := TryLock(name)
		lock.Release()
	}
	locks, _ := subdir("locks")
	os.WriteFile(filepath.Join(locks, "watch-"+gone+".owner"), []byte(`{"token":"x"}`), 0o600)
	liveLock, _, _ := TryLock("inbox-" + s.Session)
	liveLock.Release()

	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	for file, kept := range map[string]bool{oldTmp: false, newTmp: true, oldTaken: false, other: true,
		filepath.Join(locks, "inbox-"+gone+".lock"): false, filepath.Join(locks, "watch-"+gone+".lock"): false,
		filepath.Join(locks, "watch-"+gone+".owner"): false, filepath.Join(locks, "inbox-"+s.Session+".lock"): true} {
		_, err := os.Stat(file)
		if (err == nil) != kept {
			t.Errorf("%s: kept=%v, want %v", filepath.Base(file), err == nil, kept)
		}
	}
}

// Disabling abandons the queues even while the adapter still holds its lock.
func TestAbandonAll(t *testing.T) {
	_, s := queueEnv(t)
	pending := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	done := NewMessageID()
	CreateReceipt(Receipt{ID: done, CreatedAt: now(), Status: Delivered})
	awaiting := queueMessage(t, []string{outboxClaimedDir}, remoteParty, now(), Pending)
	UpdateReceipt(awaiting.ID, func(r *Receipt) { r.PostedAt, r.AckBy = now(), now()+180000 })
	posting := queueMessage(t, []string{outboxClaimedDir}, remoteParty, now(), Pending)
	UpdateReceipt(posting.ID, func(r *Receipt) { r.Posting = true })
	unposted := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)
	adapter, ok, _ := TryLock("adapter")
	if !ok {
		t.Fatal("could not take the adapter lock")
	}
	defer adapter.Release()

	if err := SetEnabled(false, Options{}); err != nil {
		t.Fatal(err)
	}
	if err := AbandonAll("cross-ping is off"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][2]string{
		pending.ID: {Undeliverable, ReasonDisabled}, awaiting.ID: {Unconfirmed, ReasonNoAck},
		posting.ID: {Unconfirmed, ReasonPostInterrupted}, unposted.ID: {Undeliverable, ReasonDisabled}, done: {Delivered, ""},
	} {
		if r := receiptOf(t, id); r.Status != want[0] || r.ReasonCode != want[1] {
			t.Errorf("%s: %s/%s, want %v", id, r.Status, r.ReasonCode, want)
		}
	}
	if r := receiptOf(t, pending.ID); r.Reason != "cross-ping is off" {
		t.Errorf("reason = %q", r.Reason)
	}
	if exists(t, inboxDir, s.Session) || PendingCount(s.Session) != 0 {
		t.Error("inbox should be gone")
	}
	for _, m := range []Message{awaiting, posting, unposted} {
		if exists(t, outboxDir, m.ID+".json") || exists(t, outboxClaimedDir, m.ID+".json") {
			t.Errorf("outbox file %s should be gone", m.ID)
		}
	}
}

// Enqueue re-checks under the queue lock.
func TestEnqueue(t *testing.T) {
	_, s := queueEnv(t)
	m := Message{ID: NewMessageID(), To: local(s), Body: "x", CreatedAt: now(), Status: Queued}
	CreateReceipt(Receipt{ID: m.ID, To: m.To, CreatedAt: m.CreatedAt, Status: Queued})
	if err := Enqueue(m, func(r *Receipt) { r.Status = Pending }); err != nil {
		t.Fatal(err)
	}
	if !exists(t, inboxDir, s.Session, m.ID+".json") || receiptOf(t, m.ID).Status != Pending {
		t.Error("message should be queued with a pending receipt")
	}
	remote := Message{ID: NewMessageID(), To: remoteParty, Body: "x", CreatedAt: now(), Status: Queued}
	CreateReceipt(Receipt{ID: remote.ID, To: remote.To, CreatedAt: remote.CreatedAt, Status: Queued})
	if err := Enqueue(remote, nil); err != nil || !exists(t, outboxDir, remote.ID+".json") {
		t.Errorf("remote enqueue = %v", err)
	}
	terminal := Message{ID: NewMessageID(), To: local(s), CreatedAt: now()}
	CreateReceipt(Receipt{ID: terminal.ID, CreatedAt: now(), Status: Undeliverable})
	if err := Enqueue(terminal, nil); err != nil || exists(t, inboxDir, s.Session, terminal.ID+".json") {
		t.Errorf("a terminal receipt must not be queued: %v", err)
	}
	// No receipt, or a receipt that cannot be updated: nothing is queued.
	orphan := Message{ID: NewMessageID(), To: local(s), CreatedAt: now()}
	if err := Enqueue(orphan, nil); err == nil || exists(t, inboxDir, s.Session, orphan.ID+".json") {
		t.Errorf("a message without a receipt must not be queued: %v", err)
	}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		blocked := Message{ID: NewMessageID(), To: local(s), CreatedAt: now()}
		CreateReceipt(Receipt{ID: blocked.ID, CreatedAt: now(), Status: Queued})
		sent, _ := subdir("sent")
		os.Chmod(sent, 0o500)
		err := Enqueue(blocked, func(r *Receipt) { r.Status = Pending })
		os.Chmod(sent, 0o700)
		if err == nil || exists(t, inboxDir, s.Session, blocked.ID+".json") {
			t.Errorf("a receipt that cannot be updated must leave nothing queued: %v", err)
		}
	}
	offline := Message{ID: NewMessageID(), To: Party{Session: idC}, CreatedAt: now()}
	var refusal *Refusal
	if err := Enqueue(offline, nil); !errors.As(err, &refusal) || refusal.Code != ReasonTargetOffline {
		t.Errorf("offline target = %v", err)
	}
	SetEnabled(false, Options{})
	if err := Enqueue(m, nil); !errors.As(err, &refusal) || refusal.Code != ReasonDisabled || refusal.Reason != "cross-ping is off." {
		t.Errorf("disabled = %v", err)
	}
}

func TestIdleSubscriptions(t *testing.T) {
	testenv.New(t)
	if HasIdleSubscriptions(idA) {
		t.Error("no subscriptions yet")
	}
	for _, subscriber := range []string{idB, idC} {
		if err := AddIdleSubscription(idA, subscriber); err != nil {
			t.Fatal(err)
		}
	}
	AddIdleSubscription(idA, idB) // subscribing twice is one subscription
	if !HasIdleSubscriptions(idA) {
		t.Fatal("subscriptions expected")
	}
	var wg sync.WaitGroup
	results := make([][]string, 4)
	for index := range results {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], _ = TakeIdleSubscriptions(idA)
		}(index)
	}
	wg.Wait()
	var all []string
	for _, taken := range results {
		all = append(all, taken...)
	}
	if len(all) != 2 || HasIdleSubscriptions(idA) {
		t.Errorf("taken %q; each subscription must be taken exactly once", all)
	}
	if err := AddIdleSubscription("../x", idB); err == nil {
		t.Error("invalid target should be refused")
	}
}

func TestOptions(t *testing.T) {
	e := testenv.New(t)
	if Enabled() || !reflect.DeepEqual(CurrentOptions(), DefaultOptions()) {
		t.Fatal("disabled cross-ping should use the defaults")
	}
	path := filepath.Join(e.CrossPingHome, "enabled.json")
	if err := paths.Prepare(e.CrossPingHome); err != nil { // private, as the product creates it
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(`{"codexApprove":["send_message","rm_rf","list_agents"],"claudeAllow":["set_name"],"wake":false}`), 0o600)
	o := CurrentOptions()
	if !Enabled() || !reflect.DeepEqual(o.CodexApprove, []string{"list_agents", "send_message"}) ||
		!reflect.DeepEqual(o.ClaudeAllow, []string{"set_name"}) || o.Wake || !o.EditGuard || len(o.AgyAllow) != 0 {
		t.Errorf("normalized options = %+v", o)
	}
	if err := SetEnabled(true, Options{CodexApprove: []string{"check_inbox"}, Wake: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"enabledAt"`) || !strings.Contains(string(data), `"editGuard": false`) {
		t.Errorf("enabled.json = %s", data)
	}
	if err := SetEnabled(false, Options{}); err != nil || Enabled() {
		t.Errorf("disable = %v", err)
	}
	if err := SetEnabled(false, Options{}); err != nil {
		t.Errorf("disabling twice = %v", err)
	}

	if got, err := ParseToolList("send_message,view", "--x"); err != nil ||
		!reflect.DeepEqual(got, []string{"list_agents", "list_reservations", "check_inbox", "send_message"}) {
		t.Errorf("ParseToolList = %q, %v", got, err)
	}
	if got, err := ParseToolList("", "--x"); err != nil || len(got) != 0 {
		t.Errorf("empty list = %q, %v", got, err)
	}
	if _, err := ParseToolList("rm_rf, view", "--codex-approve"); err == nil ||
		!strings.HasPrefix(err.Error(), "--codex-approve only accepts groups view, send, reserve, name or tools list_agents") ||
		!strings.HasSuffix(err.Error(), "got: rm_rf.") {
		t.Errorf("unknown tool error = %v", err)
	}
	if on, err := ParseSwitch(" OFF ", "--wake"); err != nil || on {
		t.Errorf("ParseSwitch(OFF) = %v, %v", on, err)
	}
	if _, err := ParseSwitch("maybe", "--wake"); err == nil || err.Error() != "--wake only accepts on or off, got: maybe." {
		t.Errorf("bad switch = %v", err)
	}
	base := Options{CodexApprove: []string{"set_name"}, Wake: true, EditGuard: true}
	merged, err := MergeOptions(base, map[string]string{"wake": "off"})
	if err != nil || !reflect.DeepEqual(merged.CodexApprove, []string{"set_name"}) || merged.Wake || !merged.EditGuard {
		t.Errorf("merge = %+v, %v", merged, err)
	}
	merged, _ = MergeOptions(Options{}, map[string]string{"approve": "send", "agyAllow": "name"})
	if !reflect.DeepEqual(merged.ClaudeAllow, []string{"send_message"}) || !reflect.DeepEqual(merged.CodexApprove, []string{"send_message"}) ||
		!reflect.DeepEqual(merged.AgyAllow, []string{"set_name"}) {
		t.Errorf("approve with a specific agy list = %+v", merged)
	}
	if _, err := MergeOptions(base, map[string]string{"wkae": "off"}); err == nil {
		t.Error("unknown option keys should be refused")
	}
}

// When a receipt cannot be written, cleanup keeps the message for a retry and reports the error;
// once writing works again the same cleanup completes.
func TestCleanupKeepsMessagesWhenReceiptWriteFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs POSIX permissions enforced for a non-root user")
	}
	_, s := queueEnv(t)
	ended := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	orphan := "12121212-aaaa-4bbb-8ccc-000000000012"
	swept := queueMessage(t, []string{inboxDir, orphan}, Party{Session: orphan, Name: "x"}, now(), Pending)
	outbound := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)

	sent, _ := subdir("sent")
	if err := os.Chmod(sent, 0o500); err != nil { // receipts readable but not writable
		t.Fatal(err)
	}
	restore := func() { os.Chmod(sent, 0o700) }
	defer restore()

	if err := EndSession(s.Session); err == nil {
		t.Error("EndSession should report the failed receipt update")
	}
	if err := Sweep(); err == nil {
		t.Error("Sweep should report the failed receipt update of the offline session")
	}
	if err := AbandonAll("cross-ping is off"); err == nil {
		t.Error("AbandonAll should report the failed receipt updates")
	}
	for _, kept := range [][]string{{inboxDir, s.Session, ended.ID + ".json"}, {inboxDir, orphan, swept.ID + ".json"},
		{outboxDir, outbound.ID + ".json"}} {
		if !exists(t, kept...) {
			t.Errorf("%s should be kept for a retry", filepath.Join(kept...))
		}
	}
	for _, m := range []Message{ended, swept, outbound} {
		if r := receiptOf(t, m.ID); r.Status != Pending {
			t.Errorf("%s changed to %s although the write failed", m.ID, r.Status)
		}
	}

	restore()
	if err := EndSession(s.Session); err != nil {
		t.Errorf("EndSession retry = %v", err)
	}
	if err := Sweep(); err != nil {
		t.Errorf("Sweep retry = %v", err)
	}
	if err := AbandonAll("cross-ping is off"); err != nil {
		t.Errorf("AbandonAll retry = %v", err)
	}
	for _, m := range []Message{ended, swept, outbound} {
		if r := receiptOf(t, m.ID); r.Status != Undeliverable {
			t.Errorf("%s after the retry = %s, want undeliverable", m.ID, r.Status)
		}
	}
	if exists(t, inboxDir, s.Session) || exists(t, inboxDir, orphan) || exists(t, outboxDir, outbound.ID+".json") {
		t.Error("files should be gone after the retry")
	}
}

// An inbox is claimed in the order messages were accepted, whatever their IDs and creation times:
// retries after Abort, earlier files without a position, claimed and new messages mixed, duplicate
// IDs and concurrent senders.
func TestInboxFIFO(t *testing.T) {
	_, s := queueEnv(t)
	stamp := now()
	enqueue := func(id, from string) Message {
		t.Helper()
		m := Message{ID: id, From: Party{Session: from, Name: from, Ref: "000000"}, To: local(s), Body: id, CreatedAt: stamp, Status: Queued}
		if err := CreateReceipt(Receipt{ID: id, From: m.From, To: m.To, CreatedAt: stamp, Status: Queued}); err != nil {
			t.Fatal(err)
		}
		if err := Enqueue(m, func(r *Receipt) { r.Status = Pending }); err != nil {
			t.Fatal(err)
		}
		return m
	}
	order := func(messages []Message) string {
		var ids []string
		for _, m := range messages {
			ids = append(ids, m.ID)
		}
		return strings.Join(ids, ",")
	}

	// Five messages of one sender within one millisecond, with IDs in reverse order.
	for _, id := range []string{"m5", "m4", "m3", "m2", "m1"} {
		enqueue(id, "sender")
	}
	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || order(messages) != "m5,m4,m3,m2,m1" {
		t.Fatalf("first claim = %s, %v", order(messages), err)
	}
	for i, m := range messages {
		if m.Seq != int64(i+1) {
			t.Errorf("%s has position %d", m.ID, m.Seq)
		}
	}
	claim.Abort()

	// After the aborted claim: a new message, a duplicate of a claimed one (not written again), and
	// an earlier file without a position, created later than all of them, which comes first.
	enqueue("m0", "other")
	enqueue("m3", "sender")
	legacy := queueMessage(t, []string{inboxDir, s.Session}, local(s), stamp+1000, Pending)
	if exists(t, inboxDir, s.Session, "m3.json") {
		t.Error("a claimed message was queued again")
	}
	claim, messages, err = ClaimInbox(s.Session)
	if want := legacy.ID + ",m5,m4,m3,m2,m1,m0"; err != nil || order(messages) != want {
		t.Fatalf("retry = %s, %v; want %s", order(messages), err, want)
	}
	if err := claim.Confirm(TransportCheckInbox); err != nil {
		t.Fatal(err)
	}

	// A duplicate of a message still in the inbox keeps its position; numbering continues from the
	// inbox's counter after everything was delivered.
	enqueue("ma", "sender")
	enqueue("mb", "sender")
	enqueue("ma", "sender")
	claim, messages, err = ClaimInbox(s.Session)
	if err != nil || order(messages) != "ma,mb" || messages[0].Seq != 7 || messages[1].Seq != 8 {
		t.Fatalf("duplicate = %s %+v, %v", order(messages), messages, err)
	}
	claim.Confirm(TransportCheckInbox)

	// Concurrent senders: unique, consecutive positions; each sender's messages in its own order.
	first := int64(9)
	const senders, each = 6, 5
	var wg sync.WaitGroup
	for k := 0; k < senders; k++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				enqueue(fmt.Sprintf("m%c%d", 'z'-k, each-i), fmt.Sprintf("s%d", k))
			}
		}(k)
	}
	wg.Wait()
	claim, messages, err = ClaimInbox(s.Session)
	if err != nil || len(messages) != senders*each {
		t.Fatalf("concurrent claim = %d, %v", len(messages), err)
	}
	last := map[string]string{}
	for i, m := range messages {
		if m.Seq != first+int64(i) {
			t.Errorf("position %d at index %d", m.Seq, i)
		}
		if previous, ok := last[m.From.Session]; ok && m.ID >= previous {
			t.Errorf("%s came after %s from %s", m.ID, previous, m.From.Session)
		}
		last[m.From.Session] = m.ID
	}
	claim.Confirm(TransportCheckInbox)
}

// Positions come from the inbox's counter, not from reading the queued messages; a missing or
// damaged counter is rebuilt from them; a counter that can't be written queues nothing; the counter
// is no message and goes with the inbox.
func TestInboxSequence(t *testing.T) {
	_, s := queueEnv(t)
	enqueue := func(id string) error {
		t.Helper()
		m := Message{ID: id, From: Party{Session: "sender", Name: "sender", Ref: "000000"}, To: local(s), Body: id, CreatedAt: now(), Status: Queued}
		if err := CreateReceipt(Receipt{ID: id, From: m.From, To: m.To, CreatedAt: m.CreatedAt, Status: Queued}); err != nil {
			t.Fatal(err)
		}
		return Enqueue(m, func(r *Receipt) { r.Status = Pending })
	}
	root, _ := subdir()
	inbox := filepath.Join(root, inboxDir, s.Session)
	counter := filepath.Join(inbox, inboxSequence)
	position := func(id string) int64 {
		t.Helper()
		var m Message
		if !ReadJSON(filepath.Join(inbox, id+".json"), &m) {
			t.Fatalf("%s is not queued", id)
		}
		return m.Seq
	}

	enqueue("m1")
	enqueue("m2")
	var last sequence
	if !ReadJSON(counter, &last) || last.Last != 2 || PendingCount(s.Session) != 2 {
		t.Fatalf("counter = %+v, pending %d", last, PendingCount(s.Session))
	}
	// A damaged queued message holding the highest position doesn't make a position reused.
	os.WriteFile(filepath.Join(inbox, "m2.json"), []byte("damaged"), 0o600)
	enqueue("m3")
	if position("m3") != 3 {
		t.Errorf("after a damaged message: position %d, want 3", position("m3"))
	}
	// A missing or damaged counter is rebuilt from the readable messages.
	os.Remove(counter)
	enqueue("m4")
	os.WriteFile(counter, []byte("damaged"), 0o600)
	enqueue("m5")
	if position("m4") != 4 || position("m5") != 5 {
		t.Errorf("rebuilt positions %d, %d; want 4, 5", position("m4"), position("m5"))
	}
	// A counter that can't be written fails the write and queues nothing.
	os.Remove(counter)
	os.Mkdir(counter, 0o700)
	if err := enqueue("m6"); err == nil || exists(t, inboxDir, s.Session, "m6.json") {
		t.Errorf("unwritable counter = %v", err)
	}
	os.Remove(counter)
	enqueue("m7")
	if position("m7") != 6 || !exists(t, inboxDir, s.Session, inboxSequence) {
		t.Errorf("after the failed write: position %d", position("m7"))
	}
	// Ending the session removes the inbox, counter included.
	if err := EndSession(s.Session); err != nil {
		t.Fatal(err)
	}
	if exists(t, inboxDir, s.Session) {
		t.Error("the inbox directory outlived the session")
	}
}

// A counter without a positive last position is rebuilt, never trusted; an exhausted counter and
// I/O errors of the counter, a message or a directory fail the write and queue nothing.
func TestInboxSequenceRecovery(t *testing.T) {
	_, s := queueEnv(t)
	enqueue := func(id string) error {
		t.Helper()
		m := Message{ID: id, From: Party{Session: "sender", Name: "sender", Ref: "000000"}, To: local(s), Body: id, CreatedAt: now(), Status: Queued}
		if err := CreateReceipt(Receipt{ID: id, From: m.From, To: m.To, CreatedAt: m.CreatedAt, Status: Queued}); err != nil {
			t.Fatal(err)
		}
		return Enqueue(m, func(r *Receipt) { r.Status = Pending })
	}
	root, _ := subdir()
	inbox := filepath.Join(root, inboxDir, s.Session)
	counter := filepath.Join(inbox, inboxSequence)
	order := func() string {
		t.Helper()
		claim, messages, err := ClaimInbox(s.Session)
		if err != nil {
			t.Fatal(err)
		}
		claim.Abort()
		var ids []string
		for _, m := range messages {
			ids = append(ids, m.ID)
		}
		return strings.Join(ids, ",")
	}

	enqueue("m9")
	enqueue("m8")
	want := "m9,m8"
	for i, content := range []string{`{}`, `{"last":0}`, `{"last":-3}`, `{"last":"7"}`, `null`, `[]`, ``} {
		os.WriteFile(counter, []byte(content), 0o600)
		id := fmt.Sprintf("m%d", i+1)
		if err := enqueue(id); err != nil {
			t.Fatalf("counter %q: %v", content, err)
		}
		want += "," + id
		if got := order(); got != want {
			t.Fatalf("counter %q: order %s, want %s", content, got, want)
		}
	}

	os.WriteFile(counter, []byte(fmt.Sprintf(`{"last":%d}`, int64(math.MaxInt64))), 0o600)
	if err := enqueue("mx"); err == nil || exists(t, inboxDir, s.Session, "mx.json") {
		t.Errorf("exhausted counter = %v", err)
	}

	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return // permissions can't make a file unreadable here
	}
	failures := map[string]func() (restore func()){
		"unreadable counter": func() func() {
			os.WriteFile(counter, []byte(`{"last":20}`), 0o600)
			os.Chmod(counter, 0)
			return func() { os.Chmod(counter, 0o600) }
		},
		"unreadable message while rebuilding": func() func() {
			os.Remove(counter)
			file := filepath.Join(root, claimedDir, s.Session, "m9.json")
			os.Chmod(file, 0)
			return func() { os.Chmod(file, 0o600) }
		},
		"unreadable directory while rebuilding": func() func() {
			os.Remove(counter)
			dir := filepath.Join(root, claimedDir, s.Session)
			os.Chmod(dir, 0)
			return func() { os.Chmod(dir, 0o700) }
		},
	}
	for name, fail := range failures {
		restore := fail()
		err := enqueue("my")
		restore()
		if err == nil || exists(t, inboxDir, s.Session, "my.json") {
			t.Errorf("%s = %v", name, err)
		}
	}
	if err := enqueue("mz"); err != nil {
		t.Fatal(err)
	}
	if got := order(); got != want+",mz" {
		t.Errorf("after the failures: %s", got)
	}
}

// An outbox message whose receipt is still queued — Enqueue wrote it and stopped before moving the
// receipt on — is completed to pending under the outbox lock by a claim or a sweep, only when the
// receipt still names the same parties and no post started; disable still abandons it.
func TestOutboxCompletesQueued(t *testing.T) {
	queueEnv(t)
	crashed := func() Message {
		t.Helper()
		return queueMessage(t, []string{outboxDir}, remoteParty, now(), Queued)
	}

	first := crashed()
	claim, messages, err := ClaimOutbox()
	if err != nil || len(messages) != 1 || messages[0].ID != first.ID || receiptOf(t, first.ID).Status != Pending {
		t.Fatalf("claim = %+v, %v; receipt %+v", messages, err, receiptOf(t, first.ID))
	}
	claim.Abort()
	claim, messages, _ = ClaimOutbox() // claimed again after an abort: unchanged
	if len(messages) != 1 || receiptOf(t, first.ID).Status != Pending {
		t.Fatalf("second claim = %+v", messages)
	}
	claim.Confirm(TransportSlackBridge)

	// A receipt naming another recipient, or with a post in progress, isn't touched or handed out.
	other := remoteParty
	other.RemoteID = strings.Repeat("f", 40)
	mismatched := crashed()
	UpdateReceipt(mismatched.ID, func(r *Receipt) { r.To = other })
	posting := crashed()
	UpdateReceipt(posting.ID, func(r *Receipt) { r.Posting = true })
	earlier := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending) // written by an earlier version
	posted := queueMessage(t, []string{outboxDir}, remoteParty, now(), Pending)
	UpdateReceipt(posted.ID, func(r *Receipt) { r.PostedAt, r.AckBy = now(), now()+180000 })
	claim, messages, err = ClaimOutbox()
	handed := map[string]bool{}
	for _, m := range messages {
		handed[m.ID] = true
	}
	if err != nil || len(messages) != 2 || !handed[earlier.ID] || !handed[posted.ID] {
		t.Errorf("claim = %v, %v", handed, err)
	}
	for _, id := range []string{mismatched.ID, posting.ID} {
		if r := receiptOf(t, id); r.Status != Queued || !exists(t, outboxClaimedDir, id+".json") {
			t.Errorf("%s = %+v", id, r)
		}
	}
	if r := receiptOf(t, posted.ID); r.Status != Pending || r.PostedAt == 0 {
		t.Errorf("posted = %+v", r)
	}
	claim.Confirm(TransportSlackBridge)

	// The sweep completes it too; disabling abandons a crashed one like any other.
	swept := crashed()
	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, swept.ID); r.Status != Pending {
		t.Errorf("after the sweep = %+v", r)
	}
	abandoned := crashed()
	if err := AbandonAll("cross-ping is off."); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, abandoned.ID); r.Status != Undeliverable || r.ReasonCode != ReasonDisabled || exists(t, outboxDir, abandoned.ID+".json") {
		t.Errorf("disabled = %+v", r)
	}
}

// A file share being completed waits 180 s for reconciliation without an adapter — past the 24 h
// lifetime too — and is left to a running adapter; then it ends unconfirmed, for a bot and a bridge
// alike, because the files may be in the channel. postedAt still comes first, terminal receipts
// don't move, and disabling settles both as unconfirmed too.
func TestSettleCompletingFiles(t *testing.T) {
	queueEnv(t)
	t0 := int64(1_800_000_000_000)
	bot := Party{Remote: true, Name: "deploy-bot", Ref: "ffffff", PeerKey: "T/B/C/RB"}
	settle := func(r Receipt, at int64, running bool) Receipt {
		Settle(&r, at, running)
		return r
	}
	bridge := Receipt{Status: Pending, To: remoteParty, CreatedAt: t0 - 30*hour, CompletingFilesAt: t0}
	if r := settle(bridge, t0+179_999, false); r.Status != Pending {
		t.Errorf("inside the window, past 24 h = %+v", r)
	}
	if r := settle(bridge, t0+3_600_000, true); r.Status != Pending {
		t.Errorf("with a running adapter = %+v", r)
	}
	if r := settle(bridge, t0+180_000, false); r.Status != Unconfirmed || r.ReasonCode != ReasonSlackError || !strings.HasPrefix(r.Reason, "file_share_unconfirmed:") {
		t.Errorf("bridge at the deadline = %+v", r)
	}
	feishu := bridge
	feishu.To = feishuParty
	if r := settle(feishu, t0+179_999, false); r.Status != Pending {
		t.Errorf("Feishu inside the window = %+v", r)
	}
	if r := settle(feishu, t0+180_000, false); r.Status != Unconfirmed || r.ReasonCode != ReasonFeishuError || !strings.HasSuffix(r.Reason, "Feishu may already have the files.") {
		t.Errorf("Feishu at the deadline = %+v", r)
	}
	botShare := bridge
	botShare.To = bot
	if r := settle(botShare, t0+180_000, false); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("bot at the deadline = %+v", r)
	}
	posted := bridge
	posted.PostedAt, posted.AckBy = t0+1000, t0+24*hour
	if r := settle(posted, t0+180_000, false); r.Status != Pending {
		t.Errorf("posted, before ackBy = %+v", r)
	}
	if r := settle(posted, t0+25*hour, false); r.ReasonCode != ReasonNoAck {
		t.Errorf("posted, after ackBy = %+v", r)
	}
	done := bridge
	done.Status = Accepted
	if r := settle(done, t0+1_000_000, false); r.Status != Accepted {
		t.Errorf("terminal = %+v", r)
	}
	// Both marks (the adapter should have cleared the first): the addressed post wins, so a bridge is
	// never reported as never having received the packet.
	both := bridge
	both.Posting = true
	if r := settle(both, t0+180_000, false); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("posting with a file share mark = %+v", r)
	}
	if r := settle(both, t0+1000, true); r.Status != Pending {
		t.Errorf("posting with a file share mark, adapter running = %+v", r)
	}
	earlier := Receipt{Status: Pending, To: remoteParty, CreatedAt: t0, Posting: true} // no completingFilesAt
	if r := settle(earlier, t0+1000, false); r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("an earlier posting receipt = %+v", r)
	}

	// Disable.
	sharingIn := func(dir string, to Party) Message {
		m := queueMessage(t, []string{dir}, to, now(), Pending)
		UpdateReceipt(m.ID, func(r *Receipt) { r.CompletingFilesAt = now() })
		return m
	}
	sharing := func(to Party) Message { return sharingIn(outboxDir, to) }
	toBot, toBridge, toFeishu := sharing(bot), sharing(remoteParty), sharingIn("outbox-feishu", feishuParty)
	postingBridge := sharing(remoteParty)
	UpdateReceipt(postingBridge.ID, func(r *Receipt) { r.Posting = true })
	accepted := sharing(remoteParty)
	UpdateReceipt(accepted.ID, func(r *Receipt) { r.Status = Accepted })
	if err := AbandonAll("cross-ping is off."); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, toBot.ID); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("disabled bot share = %+v", r)
	}
	for _, m := range []Message{toBridge, toFeishu} {
		if r := receiptOf(t, m.ID); r.Status != Unconfirmed || r.ReasonCode != ReasonDisabled || r.Reason != "cross-ping is off. The files may already have been shared." {
			t.Errorf("disabled bridge share = %+v", r)
		}
	}
	if r := receiptOf(t, postingBridge.ID); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("disabled bridge with both marks = %+v", r)
	}
	if r := receiptOf(t, accepted.ID); r.Status != Accepted {
		t.Errorf("a terminal receipt moved on disable = %+v", r)
	}
}

// The oldest undelivered message is taken from the claimed directory and the inbox in queue order;
// an empty queue, a damaged file and an invalid session ID give none.
func TestOldestPending(t *testing.T) {
	_, s := queueEnv(t)
	if id, ok := OldestPending(s.Session); ok {
		t.Fatalf("OldestPending of an empty queue = %q", id)
	}
	if _, ok := OldestPending("../x"); ok {
		t.Fatal("an invalid session ID has a pending message")
	}
	later := queueMessage(t, []string{inboxDir, s.Session}, local(s), now(), Pending)
	earlier := queueMessage(t, []string{claimedDir, s.Session}, local(s), now()-1000, Pending)
	inbox, _ := subdir(inboxDir, s.Session)
	if err := os.WriteFile(filepath.Join(inbox, NewMessageID()+".json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, ok := OldestPending(s.Session); !ok || id != earlier.ID {
		t.Errorf("OldestPending = %q, %v; want the claimed %s", id, ok, earlier.ID)
	}
	claimed, _ := subdir(claimedDir, s.Session)
	if err := os.Remove(filepath.Join(claimed, earlier.ID+".json")); err != nil {
		t.Fatal(err)
	}
	if id, ok := OldestPending(s.Session); !ok || id != later.ID {
		t.Errorf("OldestPending = %q, %v; want %s", id, ok, later.ID)
	}
}

// The oldest pending message follows the inbox's FIFO order, stays put when later messages arrive
// and while its batch is claimed or aborted, and advances once the batch is delivered.
func TestOldestPendingFollowsQueue(t *testing.T) {
	_, s := queueEnv(t)
	stamp := now()
	enqueue := func(id string) {
		t.Helper()
		m := Message{ID: id, From: Party{Session: "sender", Name: "sender", Ref: "000000"}, To: local(s), Body: id, CreatedAt: stamp, Status: Queued}
		if err := CreateReceipt(Receipt{ID: id, From: m.From, To: m.To, CreatedAt: stamp, Status: Queued}); err != nil {
			t.Fatal(err)
		}
		if err := Enqueue(m, func(r *Receipt) { r.Status = Pending }); err != nil {
			t.Fatal(err)
		}
	}
	oldest := func(want string) {
		t.Helper()
		id, ok := OldestPending(s.Session)
		if want == "" && ok || want != "" && (!ok || id != want) {
			t.Fatalf("OldestPending = %q, %v; want %q", id, ok, want)
		}
	}
	oldest("")
	for _, id := range []string{"m3", "m1", "m2"} { // accepted in this order within one millisecond
		enqueue(id)
	}
	oldest("m3")
	enqueue("m0") // a later arrival
	oldest("m3")
	claim, messages, err := ClaimInbox(s.Session)
	if err != nil || claim == nil || len(messages) != 4 {
		t.Fatalf("ClaimInbox = %v, %d messages, %v", claim, len(messages), err)
	}
	oldest("m3") // claimed, not yet delivered
	claim.Abort()
	oldest("m3")
	claim, _, _ = ClaimInbox(s.Session)
	if err := claim.Confirm(TransportAgyHook); err != nil {
		t.Fatal(err)
	}
	oldest("")
	enqueue("m5")
	enqueue("m4")
	oldest("m5")
}

var feishuParty = Party{Remote: true, Channel: ChannelFeishu, PeerKey: "feishu/tk/cli_a/oc_c/ou_p", Name: "host/peer",
	Ref: "fedcba", Host: "host", RemoteID: strings.Repeat("b", 40)}

// enqueueRemote writes a remote message through Enqueue, as core does.
func enqueueRemote(t *testing.T, to Party) (Message, error) {
	t.Helper()
	m := Message{ID: NewMessageID(), From: Party{Session: idA, Name: "a", Ref: "000000"}, To: to, Body: "x", CreatedAt: now(), Status: Queued}
	if err := CreateReceipt(Receipt{ID: m.ID, From: m.From, To: m.To, CreatedAt: m.CreatedAt, Status: Queued}); err != nil {
		t.Fatal(err)
	}
	return m, Enqueue(m, func(r *Receipt) { r.Status = Pending })
}

// Each remote channel has its own outbox; a party without a channel is Slack's; an unknown channel
// is refused.
func TestOutboxByChannel(t *testing.T) {
	queueEnv(t)
	slack, err := enqueueRemote(t, remoteParty)
	if err != nil {
		t.Fatal(err)
	}
	feishu, err := enqueueRemote(t, feishuParty)
	if err != nil {
		t.Fatal(err)
	}
	if !exists(t, outboxDir, slack.ID+".json") || !exists(t, "outbox-feishu", feishu.ID+".json") || exists(t, outboxDir, feishu.ID+".json") {
		t.Fatal("the messages are not in their channels' outboxes")
	}
	claim, messages, err := ClaimOutbox()
	if err != nil || len(messages) != 1 || messages[0].ID != slack.ID {
		t.Fatalf("ClaimOutbox = %v, %v", messages, err)
	}
	claim.Abort()
	claim, messages, err = ClaimOutboxFor(ChannelFeishu)
	if err != nil || len(messages) != 1 || messages[0].ID != feishu.ID || messages[0].To.Channel != ChannelFeishu {
		t.Fatalf("ClaimOutboxFor(feishu) = %v, %v", messages, err)
	}
	if err := claim.Confirm(TransportFeishuBridge); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, feishu.ID); r.Status != Delivered || r.Transport.Kind != TransportFeishuBridge || exists(t, "outbox-feishu-claimed", feishu.ID+".json") {
		t.Errorf("confirmed Feishu message: %+v", r)
	}
	if _, _, err := ClaimOutboxFor("teams"); err == nil {
		t.Error("an unknown channel was claimed")
	}
	_, err = enqueueRemote(t, Party{Remote: true, Channel: "teams", PeerKey: "x", Name: "h/n", Ref: "aaaaaa"})
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != ReasonQueueFailed {
		t.Errorf("Enqueue to an unknown channel = %v", err)
	}
}

// A post in progress is settled only when its own channel's adapter is not running; disabling
// settles both outboxes.
func TestOutboxAdapterByChannel(t *testing.T) {
	queueEnv(t)
	posting := func(to Party) Message {
		t.Helper()
		m, err := enqueueRemote(t, to)
		if err != nil {
			t.Fatal(err)
		}
		UpdateReceipt(m.ID, func(r *Receipt) { r.Posting = true })
		return m
	}
	slack, feishu := posting(remoteParty), posting(feishuParty)
	adapter, ok, err := TryLock("feishu-adapter") // the Feishu adapter runs; Slack's doesn't
	if err != nil || !ok {
		t.Fatalf("TryLock = %v, %v", ok, err)
	}
	if err := PruneReceipts(now(), nil); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, feishu.ID); r.Status != Pending {
		t.Errorf("a Feishu post in progress was settled while its adapter runs: %+v", r)
	}
	if r := receiptOf(t, slack.ID); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted ||
		r.Reason != "The adapter stopped during a remote post. Check the thread before retrying." {
		t.Errorf("a Slack post without its adapter: %+v", r)
	}
	adapter.Release()
	if err := PruneReceipts(now(), nil); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, feishu.ID); r.Status != Unconfirmed || r.ReasonCode != ReasonPostInterrupted {
		t.Errorf("a Feishu post after its adapter stopped: %+v", r)
	}

	waiting, _ := enqueueRemote(t, feishuParty)
	if err := AbandonAll("cross-ping is off."); err != nil {
		t.Fatal(err)
	}
	if r := receiptOf(t, waiting.ID); r.Status != Undeliverable || r.ReasonCode != ReasonDisabled || exists(t, "outbox-feishu", waiting.ID+".json") {
		t.Errorf("disable left the Feishu outbox: %+v", r)
	}
}
