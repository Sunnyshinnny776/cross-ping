package store

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// On Windows: a reader that opened the record with delete sharing does not block the replacement
// and keeps reading the old document, while a new read sees the new one. A reader that opened it
// without delete sharing still blocks the replacement until the retry bound.
func TestReplaceWhileReading(t *testing.T) {
	e := testenv.New(t)
	path := filepath.Join(e.Root, "record.json")
	if err := WriteJSON(path, map[string]string{"v": "old"}); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(e.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	held, err := root.Open("record.json")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := WriteJSON(path, map[string]string{"v": "new"}); err != nil || time.Since(start) > renameRetry/2 {
		t.Fatalf("replacement under a sharing reader = %v after %v", err, time.Since(start))
	}
	if old, err := io.ReadAll(held); err != nil || !recordIs(old, "old") {
		t.Errorf("the open reader saw %q, %v; want the old document", old, err)
	}
	held.Close()
	var v map[string]string
	if !ReadJSON(path, &v) || v["v"] != "new" {
		t.Errorf("a new read = %v", v)
	}

	previous := renameRetry
	renameRetry = 100 * time.Millisecond
	t.Cleanup(func() { renameRetry = previous })
	plain, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if err := WriteJSON(path, map[string]string{"v": "blocked"}); err == nil {
		t.Error("a reader without delete sharing did not block the replacement")
	}
}

// recordIs reports whether data is a record whose v is want.
func recordIs(data []byte, want string) bool {
	var v map[string]string
	return json.Unmarshal(data, &v) == nil && v["v"] == want
}
