//go:build darwin || linux

package feishu

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/feishu/feishutest"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// writeFiles puts contents under a fresh working directory of src and returns the names.
func writeFiles(t *testing.T, src device, contents ...[]byte) []string {
	t.Helper()
	selectStore(t, src.layout)
	cwd := t.TempDir()
	if _, err := store.Upsert(store.Registration{ID: src.session.Session, Cwd: cwd}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i, data := range contents {
		name := filepath.Join("dir"+string(rune('a'+i)), "证据.bin")
		if err := os.MkdirAll(filepath.Join(cwd, filepath.Dir(name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return names
}

// sendFilesFrom writes contents under a fresh working directory of src and sends them.
func sendFilesFrom(t *testing.T, src device, to core.Party, contents ...[]byte) core.Receipt {
	t.Helper()
	names := writeFiles(t, src, contents...)
	r, err := core.Send(core.SendRequest{From: core.LocalParty(src.session), To: to, Attachments: names, Summary: "附件"})
	if err != nil || r.Status != store.Pending {
		t.Fatalf("enqueue files: %+v %v", r, err)
	}
	return r
}

func settled(t *testing.T, ctx context.Context, d device, id string) store.Receipt {
	t.Helper()
	selectStore(t, d.layout)
	return waitReceipt(t, ctx, id, func(r store.Receipt) bool { return store.Terminal(r.Status) })
}

// receivedFiles claims d's inbox and returns the single message's saved file contents.
func receivedFiles(t *testing.T, d device) (core.Message, [][]byte) {
	t.Helper()
	selectStore(t, d.layout)
	claim, items, err := store.ClaimInbox(d.session.Session)
	if err != nil || len(items) != 1 {
		t.Fatalf("inbox: %+v %v", items, err)
	}
	if err = claim.Confirm(store.TransportCheckInbox); err != nil {
		t.Fatal(err)
	}
	var got [][]byte
	for _, path := range items[0].Attachments {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, b)
	}
	return items[0], got
}

func savedBatches(t *testing.T, d device) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(filepath.Join(d.home, "var", "attachments"), func(path string, e os.DirEntry, err error) error {
		if err == nil && e.IsDir() && strings.HasPrefix(e.Name(), "s") && len(e.Name()) == 41 {
			n++
		}
		return nil
	})
	return n
}

func TestFilesBothWaysRecoverAndNeverSaveTwice(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	if !toB.AcceptsAttachments {
		t.Fatal("peer did not advertise attachments")
	}
	first, second := bytes.Repeat([]byte{0xff, 0x00, 0x7f}, 4096), []byte("第二个附件")
	server.FailUploads(1)      // an interrupted upload is repeated
	server.LoseFileMessages(1) // a lost answer is repeated under the same uuid
	server.FailDownloads(1)    // a failed download is retried
	sent := sendFilesFrom(t, a, toB, first, second)
	r := settled(t, ctx, a, sent.ID)
	if r.Status != store.Accepted || r.AckBy != r.PostedAt+fileAckWindow.Milliseconds() {
		t.Fatalf("sender receipt: %+v", r)
	}
	if server.FileMessages() != 2 || server.Uploads() != 2 {
		t.Fatalf("file messages %d, uploads %d", server.FileMessages(), server.Uploads())
	}
	m, got := receivedFiles(t, b)
	if len(got) != 2 || !bytes.Equal(got[0], first) || !bytes.Equal(got[1], second) || m.From.Thread != r.Transport.Thread {
		t.Fatalf("received %d files, thread %s", len(got), m.From.Thread)
	}
	if envelope := core.FormatEnvelope(m); !strings.Contains(envelope, m.Attachments[0]) ||
		!strings.Contains(envelope, "Files downloaded from Feishu") || strings.Contains(envelope, "Slack") {
		t.Fatalf("envelope: %q", envelope)
	}

	// B answers with a file on the original message.
	selectStore(t, b.layout)
	to, err := core.ResolveSendTarget(core.Address(m.From), core.LocalParty(b.session), nil, nil, ResolveThread)
	if err != nil {
		t.Fatal(err)
	}
	answer := []byte("reply file")
	back := settled(t, ctx, b, sendFilesFrom(t, b, to, answer).ID)
	if back.Status != store.Accepted || back.Transport.Thread != r.Transport.Thread {
		t.Fatalf("reply receipt: %+v", back)
	}
	if _, got := receivedFiles(t, a); len(got) != 1 || !bytes.Equal(got[0], answer) {
		t.Fatal("reply file differs")
	}

	// Redelivery repeats the ACK but neither delivers nor saves again.
	batches := savedBatches(t, b)
	answered := len(server.Answers())
	server.Redeliver(b.app)
	for len(server.Answers()) < answered+2 {
		select {
		case <-ctx.Done():
			t.Fatal("redelivered events were not answered")
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(300 * time.Millisecond) // let the routing pass handle the staged copies
	selectStore(t, b.layout)
	if _, items, err := store.ClaimInbox(b.session.Session); err != nil || len(items) != 0 || savedBatches(t, b) != batches {
		t.Fatalf("redelivery delivered %d items, batches %d → %d", len(items), batches, savedBatches(t, b))
	}
}

// refusedBy sends one file from a to b and returns the settled sender receipt.
func refusedBy(t *testing.T, inject func(*feishutest.Server)) store.Receipt {
	t.Helper()
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	inject(server)
	r := settled(t, ctx, a, sendFilesFrom(t, a, toB, []byte("payload")).ID)
	selectStore(t, b.layout)
	if _, items, err := store.ClaimInbox(b.session.Session); err != nil || len(items) != 0 || savedBatches(t, b) != 0 {
		t.Fatalf("refused batch reached the recipient: %d items", len(items))
	}
	return r
}

func TestHashMismatchIsRefusedWithoutSaving(t *testing.T) {
	r := refusedBy(t, (*feishutest.Server).CorruptDownloads)
	if r.Status != store.Undeliverable || r.ReasonCode != store.ReasonRemoteRefused || !strings.Contains(r.Reason, "file_hash_mismatch") {
		t.Fatalf("receipt: %+v", r)
	}
}

func TestShortDownloadIsRefusedWithoutSaving(t *testing.T) {
	r := refusedBy(t, (*feishutest.Server).ShortDownloads)
	if r.Status != store.Undeliverable || !strings.Contains(r.Reason, "file_size_mismatch") {
		t.Fatalf("receipt: %+v", r)
	}
}

func TestMissingResourceScopeIsDiagnosed(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	server.WithoutResourceScope(b.app)
	r := settled(t, ctx, a, sendFilesFrom(t, a, toB, []byte("payload")).ID)
	if r.Status != store.Undeliverable || !strings.Contains(r.Reason, "missing_resource_permission") {
		t.Fatalf("receipt: %+v", r)
	}
	log, err := os.ReadFile(filepath.Join(b.dir, "adapter.log"))
	if err != nil || !strings.Contains(string(log), "Add im:resource and publish a new app version.") || strings.Contains(string(log), b.app.Secret) {
		t.Fatalf("receiver log: %q %v", log, err)
	}
}

func TestFeishuFileLimitsRefuseBeforeUpload(t *testing.T) {
	ctx, server, a, b := newDevices(t)
	toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
	waitDirectory(t, ctx, b, "alpha", "reviewer")
	// Core refuses both before copying or queueing anything.
	for want, data := range map[string][]byte{"30 MB": make([]byte, MaxFileBytes+1), "empty": {}} {
		names := writeFiles(t, a, data)
		r, err := core.Send(core.SendRequest{From: core.LocalParty(a.session), To: toB, Attachments: names})
		if err == nil || r.Status != store.Undeliverable || r.ReasonCode != store.ReasonAttachmentRejected || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: %+v %v", want, r, err)
		}
		if _, err := os.Stat(filepath.Join(a.state, "attachments", r.ID)); !os.IsNotExist(err) {
			t.Fatalf("%s: snapshot left behind: %v", want, err)
		}
	}
	if server.Uploads() != 0 {
		t.Fatalf("uploads: %d", server.Uploads())
	}
}

// A machine that only runs the Feishu worker still prunes expired attachments, even while
// Feishu cannot be reached.
func TestWorkerMaintainsAttachmentsWhileDisconnected(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	now := time.Now()
	save := func(id string, at time.Time) string {
		t.Helper()
		local := localFileID("feishu/t1/cli_a/oc_1/ou_b", FileRef{MessageID: "om_" + id})
		files, err := attach.SaveDownloads(at.Format(time.DateOnly), id, []attach.Download{{ID: local, Name: "notes.txt", Size: 5}},
			func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("notes")), nil })
		if err != nil {
			t.Fatal(err)
		}
		if err = os.Chtimes(filepath.Dir(filepath.Dir(files[0])), at, at); err != nil {
			t.Fatal(err)
		}
		return files[0]
	}
	expired := save("s"+strings.Repeat("1", 40), now.AddDate(0, 0, -5))
	fresh := save("s"+strings.Repeat("2", 40), now)

	// Run the real check once at worker start instead of at the next minute tick.
	original := startMaintenance
	defer func() { startMaintenance = original }()
	checked, stopped := make(chan error, 1), false
	startMaintenance = func(ctx context.Context, diagnostics func(error)) func() {
		_, err := core.MaintainAttachments(ctx, now.UnixMilli(), "", false)
		diagnostics(errors.New("sentinel scan failure"))
		checked <- err
		return func() { stopped = true }
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runWorker(ctx, l, func(run context.Context, w *worker) error {
			c := NewClient("https://feishu.invalid", "cli_a", "secret", failingTransport{})
			return newAdapter(w, config{AppID: "cli_a", ChatID: "oc_1", Peers: []Peer{{OpenID: "ou_b"}}}, c).serve(run, fastTiming)
		})
	}()
	select {
	case err := <-checked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker never started attachment maintenance")
	}
	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired attachment kept: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh attachment removed: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("worker ended after a failed check: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	<-done
	if !stopped {
		t.Fatal("maintenance outlived the worker")
	}
	log, err := os.ReadFile(filepath.Join(l.dir, "adapter.log"))
	if err != nil || !strings.Contains(string(log), "attachment maintenance: sentinel scan failure") {
		t.Fatalf("log %q %v", log, err)
	}
}

// One file that never transfers must not hold up anything else.
func TestFailingFileDoesNotBlockOtherMessages(t *testing.T) {
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			ctx, server, a, b := newDevices(t)
			toB := waitDirectory(t, ctx, a, "beta", "reviewer").Party
			toA := waitDirectory(t, ctx, b, "alpha", "reviewer").Party
			fail := map[string]func(int){"upload": server.FailUploads, "download": server.FailDownloads}[direction]
			fail(1 << 20)
			file := sendFilesFrom(t, a, toB, []byte("stuck"))
			time.Sleep(3 * time.Second) // let the transfer fail more than once
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			for _, route := range []struct {
				from device
				to   core.Party
			}{{a, toB}, {b, toA}} {
				selectStore(t, route.from.layout)
				sent, err := core.Send(core.SendRequest{From: core.LocalParty(route.from.session), To: route.to, Body: "unrelated text"})
				if err != nil {
					t.Fatal(err)
				}
				if r := waitReceipt(t, bounded, sent.ID, func(r store.Receipt) bool { return store.Terminal(r.Status) }); r.Status != store.Accepted {
					t.Fatalf("unrelated text from %s: %+v", route.from.host, r)
				}
			}
			fail(0)
			if r := settled(t, ctx, a, file.ID); r.Status != store.Accepted {
				t.Fatalf("file after recovery: %+v", r)
			}
		})
	}
}
