//go:build darwin || linux

package slack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestTwoWorkersFileShareRecoveryAndForward(t *testing.T) {
	ctx, server, a, b := newTextDevices(t)
	dest := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	if !dest.AcceptsAttachments {
		t.Fatal("receiver did not advertise file support")
	}
	selectStore(t, a.layout)
	cwd := t.TempDir()
	if _, err := store.Upsert(store.Registration{ID: a.session.Session, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	inputs := []string{"first/evidence.bin", "second/evidence.bin"}
	data := [][]byte{bytes.Repeat([]byte{0xff, 0x02, 0x00}, 1024), []byte("第二个附件")}
	for i, name := range inputs {
		path := filepath.Join(cwd, name)
		if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data[i], 0600); err != nil {
			t.Fatal(err)
		}
	}
	server.LoseNextCompletion()
	release := server.HoldThreadReplies(b.app)
	defer release()
	r, err := core.Send(core.SendRequest{From: core.LocalParty(a.session), To: dest, Attachments: inputs, Summary: "两个证据文件"})
	if err != nil || r.Status != store.Pending {
		t.Fatal(r, err)
	}
	if err = os.WriteFile(filepath.Join(cwd, inputs[0]), []byte("edited after enqueue"), 0600); err != nil {
		t.Fatal(err)
	}
	if !testenv.Eventually(4*time.Second, func() bool { n, c := server.FileCounts(); return n == 2 && c == 1 }) {
		t.Fatal("share not completed")
	}
	before := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return r.CompletingFilesAt != 0 })
	a.crash()
	var saved uploadBatch
	if err = readJSON(filepath.Join(a.state, "slack-uploads", r.ID+".json"), &saved); err != nil || len(saved.Files) != 2 {
		t.Fatal(saved, err)
	}
	a.restart()
	posted := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return r.PostedAt != 0 || store.Terminal(r.Status) })
	if posted.Status != store.Pending || posted.CompletingFilesAt != 0 || posted.PostedAt < before.CompletingFilesAt || posted.AckBy != posted.PostedAt+86400000 || len(posted.Attachments) != 0 {
		t.Fatalf("unexpected posted receipt: %+v", posted)
	}
	thread := posted.Transport.Thread
	packets := packetsIn(t, server, b.app.UserID, thread, "message-files", r.ID)
	if len(packets) != 1 || len(packets[0].Files) != 2 || packets[0].Files[0] != saved.Files[0].ID || packets[0].Files[1] != saved.Files[1].ID {
		t.Fatal("published another file set")
	}
	release()
	if end := waitReceipt(t, ctx, r.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) }); end.Status != store.Accepted {
		t.Fatalf("peer ACK: %+v", end)
	}
	n, c := server.FileCounts()
	if n != 2 || c != 1 {
		t.Fatalf("duplicate upload/completion: %d/%d", n, c)
	}
	selectStore(t, b.layout)
	claim, msgs, err := store.ClaimInbox(b.session.Session)
	if err != nil || len(msgs) != 1 {
		t.Fatal(msgs, err)
	}
	m := msgs[0]
	if len(m.Attachments) != 2 || m.Summary != r.Summary || m.Body != "" || m.From.Thread != thread {
		t.Fatalf("file envelope: %+v", m)
	}
	for i, path := range m.Attachments {
		buf, e := os.ReadFile(path)
		if e != nil || sha256.Sum256(buf) != sha256.Sum256(data[i]) {
			t.Fatalf("hash mismatch: %d %v", i, e)
		}
		if filepath.Base(path) != "evidence.bin" || filepath.Base(filepath.Dir(path)) != saved.Files[i].ID || filepath.Base(filepath.Dir(filepath.Dir(path))) != m.ID {
			t.Fatal("wrong archive path", path)
		}
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	to := lookupTestReply(t, b, core.Address(m.From))
	back, err := core.Send(core.SendRequest{From: core.LocalParty(b.session), To: to, Attachments: m.Attachments[:1], Body: "forward 1", Summary: "原线程转发"})
	if err != nil {
		t.Fatal(err)
	}
	if end := waitReceipt(t, ctx, back.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) }); end.Status != store.Accepted || end.Transport.Thread != thread {
		t.Fatalf("return ACK: %+v", end)
	}
	selectStore(t, a.layout)
	claim, msgs, err = store.ClaimInbox(a.session.Session)
	if err != nil || len(msgs) != 1 || len(msgs[0].Attachments) != 1 {
		t.Fatal(msgs, err)
	}
	buf, err := os.ReadFile(msgs[0].Attachments[0])
	if err != nil || sha256.Sum256(buf) != sha256.Sum256(data[0]) || msgs[0].Summary != back.Summary {
		t.Fatal("return hash or summary mismatch", err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
}

// One file that never transfers must not hold up anything else.
func TestFailingFileDoesNotBlockOtherMessages(t *testing.T) {
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			ctx, server, a, b := newTextDevices(t)
			toB := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
			toA := waitDirectory(t, ctx, b, a.host, a.session.Name).Party
			server.FailFiles(direction, true)
			selectStore(t, a.layout)
			cwd := t.TempDir()
			if _, err := store.Upsert(store.Registration{ID: a.session.Session, Cwd: cwd}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(cwd, "stuck.bin"), []byte("stuck"), 0600); err != nil {
				t.Fatal(err)
			}
			file, err := core.Send(core.SendRequest{From: core.LocalParty(a.session), To: toB, Attachments: []string{"stuck.bin"}, Summary: "file"})
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Second) // let the transfer fail more than once
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for _, route := range []struct {
				from textDevice
				to   core.Party
			}{{a, toB}, {b, toA}} {
				sent := sendThreadText(t, route.from, route.to, "unrelated text")
				if r := waitReceipt(t, bounded, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) }); r.Status != store.Accepted {
					t.Fatalf("unrelated text from %s: %+v", route.from.host, r)
				}
			}
			server.FailFiles(direction, false)
			selectStore(t, a.layout)
			if r := waitReceipt(t, ctx, file.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) }); r.Status != store.Accepted {
				t.Fatalf("file after recovery: %+v", r)
			}
		})
	}
}
