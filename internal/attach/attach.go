// Package attach enforces attachment boundaries independently of transport and receipt storage.
package attach

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxFiles = 8
const MaxBytes int64 = 32 << 20

type SnapshotRequest struct {
	MessageID     string
	SenderSession string
	SenderCwd     string
	Paths         []string
	Source        string
	ReceivedBy    func(messageID string) (recipient string, saved []string, ok bool, err error)
	// CheckFile, when set, can refuse an authorized file by its size before it is copied,
	// for a recipient channel's own limits. Its error is returned unchanged.
	CheckFile func(size int64) error
}
type SnapshotFile struct {
	Path, Name string
	Size       int64
}

var (
	outID          = regexp.MustCompile(`^m[a-z0-9]{1,64}$`)
	inID           = regexp.MustCompile(`^s[0-9a-f]{40}$`)
	fileID         = regexp.MustCompile(`^F[A-Z0-9]{1,63}$`)
	sessionID      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	reservedName   = regexp.MustCompile(`(?i)^(CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[0-9¹²³]|LPT[0-9¹²³])$`)
	errPrivate     = errors.New("Files in the cross-ping home or state directory cannot be shared.")
	errOutside     = errors.New("Use share_files with an absolute path to send a file outside your working directory.")
	errChanged     = errors.New("Attachment changed during the snapshot; retry the send.")
	errUnsupported = errors.New("Verified file attachments are unavailable on this platform.")
)

func validName(name string) bool {
	first, _, _ := strings.Cut(name, ".")
	return name != "" && len(name) <= 255 && utf8.ValidString(name) && !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ") &&
		!strings.ContainsAny(name, `/\<>:"|?*`) && strings.IndexFunc(name, unicode.IsControl) < 0 && !reservedName.MatchString(strings.TrimRight(first, " "))
}

func validDay(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Format(time.DateOnly) == s
}

// Download describes server-verified metadata for one received file.
type Download struct {
	ID   string
	Name string
	Size int64
}

// Usage is a point-in-time estimate of managed private payloads. Bytes is the
// sum of file lengths; filesystem allocation and workspace copies are excluded.
type Usage struct {
	Bytes int64
	Files int
}
