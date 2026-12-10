package store

import (
	"errors"
	"os"
	"testing"
	"time"
)

// A read refused by a concurrent replacement is retried within the bound and then returns the
// content; a lasting refusal returns its error after the bound; any other error, including a
// missing file, returns at once.
func TestReadFileRetriesReplacementCollisions(t *testing.T) {
	collision := errors.New("being replaced")
	previousRead, previousCollides, previousRetry := readFile, collides, readRetry
	t.Cleanup(func() { readFile, collides, readRetry = previousRead, previousCollides, previousRetry })
	collides = func(err error) bool { return errors.Is(err, collision) }
	readRetry = 200 * time.Millisecond

	calls := 0
	readFile = func(string) ([]byte, error) {
		if calls++; calls <= 2 {
			return nil, collision
		}
		return []byte(`{"ok":true}`), nil
	}
	if data, err := ReadFile("x"); err != nil || string(data) != `{"ok":true}` || calls != 3 {
		t.Errorf("after two collisions = %q, %v, %d calls", data, err, calls)
	}

	calls = 0
	readFile = func(string) ([]byte, error) { calls++; return nil, collision }
	start := time.Now()
	if _, err := ReadFile("x"); !errors.Is(err, collision) || time.Since(start) < readRetry || calls < 2 {
		t.Errorf("lasting collision = %v after %v, %d calls", err, time.Since(start), calls)
	}

	for _, other := range []error{os.ErrNotExist, errors.New("disk error")} {
		calls = 0
		readFile = func(string) ([]byte, error) { calls++; return nil, other }
		if _, err := ReadFile("x"); !errors.Is(err, other) || calls != 1 {
			t.Errorf("%v: %v after %d calls", other, err, calls)
		}
	}
}
