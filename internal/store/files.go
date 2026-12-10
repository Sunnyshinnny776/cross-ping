package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

var (
	sessionIDPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	localIDPattern    = regexp.MustCompile(`^m[a-z0-9]{1,64}$`)
	receivedIDPattern = regexp.MustCompile(`^s[0-9a-f]{40}$`)
)

// ValidSessionID reports whether s may be used as a session ID in a path: 1–128 characters of
// [A-Za-z0-9._-], not only dots.
func ValidSessionID(s string) bool {
	return sessionIDPattern.MatchString(s) && strings.Trim(s, ".") != ""
}

// ValidMessageID reports whether s is a local (m…) or received (s…) message ID.
func ValidMessageID(s string) bool {
	return localIDPattern.MatchString(s) || receivedIDPattern.MatchString(s)
}

// NewMessageID returns a new local message ID: "m", the current time in milliseconds in base 36,
// then 10 random lowercase hex digits.
func NewMessageID() string {
	return "m" + strconv.FormatInt(time.Now().UnixMilli(), 36) + randomHex(5)
}

func randomHex(bytes int) string {
	buffer := make([]byte, bytes)
	if _, err := rand.Read(buffer); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return hex.EncodeToString(buffer)
}

// renameRetry is how long a Windows writer retries a rename that another process blocks.
var renameRetry = time.Second

// WriteJSON writes v to path atomically: the whole document goes to a temporary file in the same
// directory, created 0600, which then replaces path.
func WriteJSON(path string, v any) error {
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(v); err != nil {
		return fmt.Errorf("couldn't write %s: %w", path, err)
	}
	temporary := fmt.Sprintf("%s.%d.%s.tmp", path, os.Getpid(), randomHex(4))
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("couldn't write %s: %w", path, err)
	}
	_, err = file.Write(content.Bytes())
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = rename(temporary, path)
	}
	if err != nil {
		os.Remove(temporary)
		return fmt.Errorf("couldn't write %s: %w", path, err)
	}
	return nil
}

func rename(from, to string) error {
	err := replaceFile(from, to)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	// A reader that opened the target without delete sharing makes the replacement fail with access
	// denied or a sharing violation; it succeeds once that reader closes it.
	deadline := time.Now().Add(renameRetry)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		if err = replaceFile(from, to); err == nil {
			return nil
		}
	}
	return err
}

// readRetry is how long a Windows reader retries an open that collides with an atomic replacement;
// var for tests.
var readRetry = time.Second

// readFile and collides are readStateFile and replacementCollision; vars for tests.
var (
	readFile = readStateFile
	collides = replacementCollision
)

// ReadFile reads a state file that writers replace atomically. On Windows it opens the file with
// delete sharing, so it doesn't block a replacement, and an open that still fails with a sharing
// violation is retried every 10 ms for up to 1 s before the error is returned. Any other error,
// such as access denied or a missing file, returns at once. Elsewhere it is os.ReadFile.
func ReadFile(path string) ([]byte, error) {
	data, err := readFile(path)
	if err == nil || !collides(err) {
		return data, err
	}
	deadline := time.Now().Add(readRetry)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		if data, err = readFile(path); err == nil || !collides(err) {
			return data, err
		}
	}
	return data, err
}

// ReadJSON reads path into v. It reports false for a missing, empty or unreadable file and for
// content that is not a JSON object, and never fails the caller.
func ReadJSON(path string, v any) bool {
	return readRecord(path, v) == recordOK
}

// recordState distinguishes why a record could not be used.
type recordState int

const (
	recordOK      recordState = iota
	recordMissing             // the file does not exist
	recordInvalid             // the file exists but is empty or not a JSON object
	recordError               // the file could not be read
)

func readRecord(path string, v any) recordState {
	state, _ := readRecordErr(path, v)
	return state
}

func readRecordErr(path string, v any) (recordState, error) {
	data, err := ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return recordMissing, nil
	}
	if err != nil {
		return recordError, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || json.Unmarshal(trimmed, v) != nil {
		return recordInvalid, nil
	}
	return recordOK, nil
}

// subdir returns the prepared state subdirectory made of parts.
func subdir(parts ...string) (string, error) {
	root, err := paths.StateDir()
	if err != nil {
		return "", err
	}
	if err := paths.Prepare(root); err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return root, nil
	}
	dir := filepath.Join(append([]string{root}, parts...)...)
	if err := paths.Prepare(dir); err != nil {
		return "", err
	}
	return dir, nil
}
