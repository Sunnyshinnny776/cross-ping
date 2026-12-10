package slack

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func TestFileReplyOnOriginalTextThread(t *testing.T) {
	ctx, server, a, b := newTextDevices(t)
	target := waitDirectory(t, ctx, a, b.host, b.session.Name).Party
	waitDirectory(t, ctx, b, a.host, a.session.Name)
	question := sendThreadText(t, a, target, "Can you send the report?")
	incoming, parent := receiveThreadText(t, ctx, a, b, question, "")
	if len(incoming.Attachments) != 0 || incoming.From.Provider != "codex" || b.session.Provider != "claude" {
		t.Fatalf("unexpected opening message: %+v", incoming)
	}

	// The reply uploads a new local file from B's registered working
	// directory. Its destination comes from the text envelope that B received.
	replyTo := lookupTestReply(t, b, core.Address(incoming.From))
	cwd := t.TempDir()
	sender, err := store.Upsert(store.Registration{ID: b.session.Session, Cwd: cwd})
	if err != nil {
		t.Fatal(err)
	}
	const name = "report.bin"
	original := []byte("report\x00\xff\r\n第二行")
	if err := os.WriteFile(filepath.Join(cwd, name), original, 0600); err != nil {
		t.Fatal(err)
	}
	const answer = "Here is the report."
	reply, err := core.Send(core.SendRequest{From: core.LocalParty(sender), To: replyTo,
		Body: answer, Summary: answer, Attachments: []string{name}, AttachmentSource: core.SourceCWD})
	if err != nil || reply.Status != store.Pending {
		t.Fatalf("file reply was not queued: %+v %v", reply, err)
	}
	end := waitReceipt(t, ctx, reply.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) })
	if end.Status != store.Accepted || end.Transport == nil || end.Transport.Thread != parent {
		t.Fatalf("file reply receipt: %+v", end)
	}
	packets := packetsIn(t, server, a.app.UserID, parent, "message-files", reply.ID)
	if len(packets) != 1 || len(packets[0].Files) != 1 || len(packetsIn(t, server, a.app.UserID, "", "message-files", reply.ID)) != 0 {
		t.Fatal("expected one file reply under the question")
	}

	selectStore(t, a.layout)
	claim, items, err := store.ClaimInbox(a.session.Session)
	if claim != nil {
		defer claim.Abort()
	}
	if err != nil || len(items) != 1 {
		t.Fatalf("original Codex inbox: %+v %v", items, err)
	}
	m := items[0]
	if m.To.Session != a.session.Session || m.From.RemoteID != digest(b.session.Session) || m.From.Thread != parent ||
		m.Body != answer || len(m.Attachments) != 1 || filepath.Base(m.Attachments[0]) != name {
		t.Fatalf("unexpected attachment envelope: %+v", m)
	}
	data, err := os.ReadFile(m.Attachments[0])
	want := sha256.Sum256(original)
	if err != nil || sha256.Sum256(data) != want {
		t.Fatalf("downloaded file hash mismatch: %v", err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	in := waitReceipt(t, ctx, m.ID, func(r store.Receipt) bool { return r.Status == store.Delivered })
	if len(in.Attachments) != 1 || in.Attachments[0] != m.Attachments[0] {
		t.Fatalf("missing local file in receipt: %+v", in)
	}
	t.Logf("question %s and file reply %s share parent %s; reply accepted, original recipient delivered; source/download SHA-256 %x", question.ID, reply.ID, parent, want)
}
