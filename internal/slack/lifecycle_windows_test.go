package slack

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
	"golang.org/x/sys/windows"
)

// A temporarily incompatible handle on stop.json must not kill the worker
// before it can read which instance was asked to stop.
func TestReadStopDuringSharingViolation(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	path := filepath.Join(l.dir, "stop.json")
	want := newUUID()
	if err := store.WriteJSON(path, map[string]string{"instance": want}); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}()
	if _, err := os.ReadFile(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("expected an active sharing violation, got %v", err)
	}

	var got string
	done := make(chan error, 1)
	go func() {
		var err error
		got, err = l.stopInstance()
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("read returned while the file was still busy: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	h = 0
	select {
	case err := <-done:
		if err != nil || got != want {
			t.Fatalf("stop record after contention = %+v, %v; want %+v", got, err, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("read did not recover after the handle was released")
	}
}
