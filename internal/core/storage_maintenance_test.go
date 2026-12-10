package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func maintenanceEnv(t *testing.T, ids ...string) *testenv.Env {
	t.Helper()
	e := testenv.New(t)
	opts := store.DefaultOptions()
	opts.Wake = false
	if err := store.SetEnabled(true, opts); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := store.Upsert(store.Registration{ID: id, Provider: "claude", Status: store.StatusBusy, Cwd: e.Root}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func TestStorageMaintenanceFifteenDayProject(t *testing.T) {
	if !attach.Supported {
		t.Skip("attachments unavailable on this platform")
	}
	e := maintenanceEnv(t, "first", "second", "third")
	work, err := filepath.EvalSymlinks(e.Root)
	if err != nil {
		t.Fatal(err)
	}
	initial := time.Now().Truncate(time.Minute)
	requests, scans := 0, 0
	m := attachmentMaintainer()
	m.measure = func() (attach.Usage, error) {
		usage, err := attach.StorageUsage()
		// Model a large standing workload without allocating GiB on a test machine.
		usage.Bytes += noticeThreshold
		scans++
		return usage, err
	}
	m.notify = func(ctx context.Context, session store.Session, used int64, files int) error {
		requests++
		return SendStorageNotice(ctx, session, used, files)
	}
	var firstPrivate, firstCopy, pending string
	for day := 0; day < 15; day++ {
		today := initial.AddDate(0, 0, day)
		mid := fmt.Sprintf("s%040x", day+1)
		files, err := attach.SaveDownloads(today.Format(time.DateOnly), mid, []attach.Download{{ID: "F1", Name: "daily.txt", Size: 4}}, func(string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("data")), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		batch := filepath.Dir(filepath.Dir(files[0]))
		if err := os.Chtimes(batch, today, today); err != nil {
			t.Fatal(err)
		}
		r := store.Receipt{ID: mid, From: store.Party{Remote: true}, To: store.Party{Session: "first"}, Status: store.Delivered, CreatedAt: today.UnixMilli(), Attachments: files}
		if day == 14 {
			// Age alone cannot delete this batch while its unread receipt is live.
			r.Status = store.Pending
			older := today.Add(-72 * time.Hour)
			if err := os.Chtimes(batch, older, older); err != nil {
				t.Fatal(err)
			}
			pending = files[0]
		}
		if err := store.CreateReceipt(r); err != nil {
			t.Fatal(err)
		}
		if day == 0 {
			firstPrivate = files[0]
			workspace, err := attach.SaveToWorkspace(work, mid, files)
			if err != nil {
				t.Fatal(err)
			}
			firstCopy = workspace[0]
			if err := os.WriteFile(firstCopy, []byte("edited"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for hour := 0; hour < 24; hour++ {
			at := today.Add(time.Duration(hour) * time.Hour).UnixMilli()
			for i, id := range []string{"first", "second", "third"} {
				result, err := m.run(context.Background(), at, id, backgroundMaintenance)
				if err != nil || result.Ran != (i == 0) {
					t.Fatalf("day %d hour %d session %s: %+v, %v", day, hour, id, result, err)
				}
			}
			if day == 0 && hour == 0 {
				msgs := notices(t, "first")
				if len(msgs) != 1 || !IsStorageNotice(msgs[0]) {
					t.Fatalf("expected a real storage notice: %+v", msgs)
				}
				if len(notices(t, "second"))+len(notices(t, "third")) != 0 {
					t.Fatal("broadcast to several sessions")
				}
			}
		}
	}
	if scans != 15*24 || requests != 1 {
		t.Fatalf("scans %d, notices %d", scans, requests)
	}
	if _, err := os.Stat(firstPrivate); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expired original remains: %v", err)
	}
	if data, err := os.ReadFile(firstCopy); err != nil || string(data) != "edited" {
		t.Errorf("workspace copy changed: %s %v", data, err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Errorf("unread batch lost: %v", err)
	}
}

func TestStorageWarningCooldown(t *testing.T) {
	maintenanceEnv(t, "one", "two")
	var usage attach.Usage
	var sent []string
	m := storageMaintainer{
		measure: func() (attach.Usage, error) { return usage, nil },
		prune:   func(int64) error { return nil },
		notify: func(_ context.Context, s store.Session, n int64, files int) error {
			if n != usage.Bytes || files != usage.Files {
				t.Fatalf("notice input (%d, %d), want %+v", n, files, usage)
			}
			sent = append(sent, s.Session)
			return nil
		},
	}
	start := time.Now().UnixMilli()
	for _, tc := range []struct {
		hour, bytes int64
		mode        maintenanceMode
		count       int
	}{
		{0, noticeThreshold - 1, backgroundMaintenance, 0},
		{1, noticeThreshold, manualMaintenance, 0},     // user gets the CLI report.
		{1, noticeThreshold, backgroundMaintenance, 1}, // same scan, pending warning.
		{24, 3 * noticeThreshold, backgroundMaintenance, 1},
		{24*7 + 1, 2*noticeThreshold - 1, backgroundMaintenance, 1},
		{24*7 + 2, 2 * noticeThreshold, backgroundMaintenance, 2},
		{24 * 8, noticeRearm, backgroundMaintenance, 2},
		{24*8 + 1, noticeRearm - 1, backgroundMaintenance, 2},
		{24 * 9, noticeThreshold, backgroundMaintenance, 2}, // recovered but inside hard cooldown.
		{24*14 + 2, noticeThreshold, backgroundMaintenance, 3},
		{24 * 16, noticeThreshold, backgroundMaintenance, 3},
	} {
		usage = attach.Usage{Bytes: tc.bytes, Files: 37}
		_, err := m.run(context.Background(), start+tc.hour*time.Hour.Milliseconds(), "two", tc.mode)
		if err != nil || len(sent) != tc.count {
			t.Fatalf("hour %d usage %d sent %v: %v", tc.hour, tc.bytes, sent, err)
		}
	}
	for _, id := range sent {
		if id != "two" {
			t.Fatalf("did not prefer the known caller: %v", sent)
		}
	}
}

func TestStoragePendingWarning(t *testing.T) {
	maintenanceEnv(t)
	var scans, attempts int
	failedSend := errors.New("uncertain send")
	m := storageMaintainer{
		measure: func() (attach.Usage, error) { scans++; return attach.Usage{Bytes: noticeThreshold, Files: 81}, nil },
		prune:   func(int64) error { return nil },
		notify: func(_ context.Context, target store.Session, n int64, files int) error {
			attempts++
			if target.Session != "later" || n != noticeThreshold || files != 81 {
				t.Fatalf("wrong pending notice %s, %d, %d", target.Session, n, files)
			}
			if attempts == 1 {
				return failedSend
			}
			return nil
		},
	}
	start := time.Now().UnixMilli()
	run := func(at int64, preferred string, mode maintenanceMode) error {
		_, err := m.run(context.Background(), at, preferred, mode)
		return err
	}
	if err := run(start, "", startupMaintenance); err != nil {
		t.Fatal(err)
	}
	if err := run(start+1, "", backgroundMaintenance); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Upsert(store.Registration{ID: "later", Provider: "claude", Status: store.StatusBusy}); err != nil {
		t.Fatal(err)
	}
	if err := run(start+2, "later", backgroundMaintenance); !errors.Is(err, failedSend) {
		t.Fatal("expected send error", err)
	}
	if scans != 1 || attempts != 1 {
		t.Fatalf("first pending warning: %d scans, %d attempts", scans, attempts)
	}
	if err := run(start+3, "later", backgroundMaintenance); err != nil || attempts != 1 {
		t.Fatal("repeated uncertain send", err)
	}
	if err := run(start+2+noticeCooldown.Milliseconds(), "", backgroundMaintenance); err != nil || attempts != 2 {
		t.Fatal("failed to retry", err)
	}
}

func TestStorageMaintenanceContentionAndRetry(t *testing.T) {
	maintenanceEnv(t)
	at := time.Now().UnixMilli()
	lock, ok, err := store.TryLock(maintenanceLock)
	if !ok || err != nil {
		t.Fatal(err)
	}
	got, err := MaintainAttachments(context.Background(), at, "", false)
	if err != nil || got.Ran {
		t.Fatalf("busy auto run: %+v, %v", got, err)
	}
	got, err = MaintainAttachments(context.Background(), at, "", true)
	if err == nil || got.Ran {
		t.Fatalf("busy manual run: %+v, %v", got, err)
	}
	lock.Release()
	fail := errors.New("storage stat failed")
	m := attachmentMaintainer()
	reads := 0
	m.measure = func() (attach.Usage, error) {
		reads++
		if reads == 1 {
			return attach.Usage{}, fail
		}
		return attach.Usage{Files: 1, Bytes: int64(30 - reads)}, nil
	}
	_, err = m.run(context.Background(), at, "", backgroundMaintenance)
	if !errors.Is(err, fail) {
		t.Fatal("scan error lost", err)
	}
	got, err = m.run(context.Background(), at+1, "", backgroundMaintenance)
	if err != nil || got.Ran || reads != 1 {
		t.Fatal("failed scan retried without waiting", err)
	}
	got, err = m.run(context.Background(), at+1, "", manualMaintenance)
	if err != nil || !got.Ran || got.ReclaimedBytes != 1 || got.Usage.Bytes != 27 {
		t.Fatal("manual retry", got, err)
	}
}

func TestStorageMaintenanceAcrossProcesses(t *testing.T) {
	const stateKey = "CROSS_PING_TEST_STORAGE_MAINTENANCE"
	if log := os.Getenv(stateKey); log != "" {
		m := attachmentMaintainer()
		m.measure = func() (attach.Usage, error) {
			f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
			if err != nil {
				return attach.Usage{}, err
			}
			_, writeErr := f.WriteString("scan\n")
			return attach.Usage{}, errors.Join(writeErr, f.Close())
		}
		if _, err := m.run(context.Background(), time.Now().UnixMilli(), "", backgroundMaintenance); err != nil {
			t.Fatal(err)
		}
		return
	}
	e := maintenanceEnv(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(e.Root, "storage-scans.txt")
	var processes []*exec.Cmd
	for range 3 {
		cmd := exec.Command(exe, "-test.run=^TestStorageMaintenanceAcrossProcesses$")
		cmd.Env = append(os.Environ(), stateKey+"="+log)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		processes = append(processes, cmd)
	}
	for _, cmd := range processes {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil || string(data) != "scan\n" {
		t.Fatalf("shared scan count: %q, %v", data, err)
	}
}

func TestStorageMaintenanceRecoversDamagedRegularMetadata(t *testing.T) {
	for i, contents := range []string{"", "{", "null", "{}", `{"nextCheckAt":1,"usedBytes":null,"files":0}`, `{"nextCheckAt":1,"usedBytes":0,"files":null}`, `{"nextCheckAt":1,"usedBytes":-1,"files":0}`, `{"nextCheckAt":1,"usedBytes":0,"files":-1}`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := maintenanceEnv(t, "recipient")
			path := filepath.Join(e.StateDir, maintenanceLock+".json")
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			start := time.Now().UnixMilli()
			prunes, messages := 0, 0
			m := storageMaintainer{
				measure: func() (attach.Usage, error) { return attach.Usage{Bytes: noticeThreshold, Files: 32}, nil },
				prune:   func(at int64) error { prunes++; return PruneReceipts(at) },
				notify:  func(context.Context, store.Session, int64, int) error { messages++; return nil },
			}
			id := "moldfixture"
			if err := store.CreateReceipt(store.Receipt{ID: id, Status: store.Delivered, CreatedAt: start - (72 * time.Hour).Milliseconds()}); err != nil {
				t.Fatal(err)
			}
			mode := manualMaintenance
			if i%2 == 1 {
				mode = backgroundMaintenance
			}
			result, err := m.run(context.Background(), start, "recipient", mode)
			if err != nil || !result.Ran || prunes != 1 || messages != 0 {
				t.Fatalf("recovery: %+v prunes=%d messages=%d err=%v", result, prunes, messages, err)
			}
			if _, found, err := store.ReadReceipt(id); err != nil || found {
				t.Fatalf("expired receipt survived: found=%v err=%v", found, err)
			}
			state, err := readMaintenance(path)
			if err != nil || state.UsedBytes != noticeThreshold || state.Files != 32 || state.NextNoticeAt != start+noticeCooldown.Milliseconds() {
				t.Fatal(state, err)
			}
			_, err = m.run(context.Background(), start+noticeCooldown.Milliseconds()-1, "recipient", backgroundMaintenance)
			if err != nil || messages != 0 {
				t.Fatal("warning before conservative cooldown", err)
			}
			_, err = m.run(context.Background(), start+noticeCooldown.Milliseconds(), "recipient", backgroundMaintenance)
			if err != nil || messages != 1 {
				t.Fatal("warning after cooldown", messages, err)
			}
		})
	}
}

func TestStorageMaintenanceRejectsUnsafeMetadata(t *testing.T) {
	e := maintenanceEnv(t, "recipient")
	path := filepath.Join(e.StateDir, maintenanceLock+".json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	if result, err := MaintainAttachments(context.Background(), at, "", true); err == nil || result.Ran {
		t.Fatalf("replaced a directory: %+v %v", result, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(e.Root, "unrelated")
		if err := os.WriteFile(target, []byte("unrelated"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("cannot create fixture symlink: %v", err)
		}
		defer os.Remove(path)
		if result, err := MaintainAttachments(context.Background(), at, "", true); err == nil || result.Ran {
			t.Fatalf("accepted symlink: %+v %v", result, err)
		}
		if dest, err := os.Readlink(path); err != nil || dest != target {
			t.Fatal("original symlink changed", dest, err)
		}
		data, err := os.ReadFile(target)
		if err != nil || string(data) != "unrelated" {
			t.Fatal("symlink target changed", err)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(path, 0600)
		if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
			t.Skip("access restrictions not enforced for this user/filesystem")
		}
		result, err := MaintainAttachments(context.Background(), at, "", true)
		if !errors.Is(err, os.ErrPermission) || result.Ran {
			t.Fatalf("permission error lost: %+v %v", result, err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "{" {
			t.Fatal("unreadable metadata was replaced", err)
		}
	})
}

func TestStorageMaintenanceClockRollback(t *testing.T) {
	maintenanceEnv(t)
	at := time.Now().UnixMilli()
	if result, err := MaintainAttachments(context.Background(), at, "", false); err != nil || !result.Ran {
		t.Fatalf("first: %+v, %v", result, err)
	}
	past := at - (5 * 24 * time.Hour).Milliseconds()
	if result, err := MaintainAttachments(context.Background(), past, "", false); err != nil || !result.Ran {
		t.Fatalf("clock rollback stopped cleanup: %+v, %v", result, err)
	}
	if result, err := MaintainAttachments(context.Background(), past-1, "", false); err != nil || result.Ran {
		t.Fatalf("near-simultaneous older timestamp ran twice: %+v, %v", result, err)
	}
}
