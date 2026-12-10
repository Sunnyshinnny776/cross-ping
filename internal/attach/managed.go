//go:build darwin || linux || windows

package attach

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

func openDirs(base string, create bool, names ...string) (*os.File, error) {
	parent, err := baseDir(base, create)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		next, err := childDir(parent, name, create)
		parent.Close()
		if err != nil {
			return nil, err
		}
		parent = next
	}
	return parent, nil
}

// removeBatch removes only managed two-level layouts, never following a link.
// Unexpected entries keep their containing directory nonempty.
func removeBatch(parent *os.File, name string, inbound bool) {
	batch, err := childDir(parent, name, false)
	if err != nil {
		return
	}
	defer batch.Close()
	removeBatchContents(batch, inbound)
	_ = unlinkChild(parent, name, true)
}

func removeBatchContents(batch *os.File, inbound bool) {
	entries, err := batch.ReadDir(-1)
	if err != nil {
		return
	}
	for _, entry := range entries {
		part := entry.Name()
		index, err := strconv.Atoi(part)
		if inbound && !fileID.MatchString(part) || !inbound && (err != nil || index < 0 || index >= MaxFiles || strconv.Itoa(index) != part) {
			continue
		}
		if !entry.IsDir() {
			continue
		}
		sub, err := childDir(batch, part, false)
		if err != nil {
			continue
		}
		leaves, err := sub.ReadDir(-1)
		if err == nil && len(leaves) == 1 && leaves[0].Type().IsRegular() && validName(leaves[0].Name()) {
			_ = unlinkChild(sub, leaves[0].Name(), false)
		}
		sub.Close()
		_ = unlinkChild(batch, part, true)
	}
}

var partialName = regexp.MustCompile(`^\.partial-([a-z0-9]+)-[0-9a-f]{16}$`)

func pruneBatches(parent *os.File, now int64, inbound bool, hasReceipt func(string) bool) {
	entries, err := parent.ReadDir(-1)
	if err != nil {
		return
	}
	for _, e := range entries {
		name, id := e.Name(), e.Name()
		if !e.IsDir() {
			continue
		}
		partial := partialName.FindStringSubmatch(name)
		if len(partial) != 0 {
			id = partial[1]
		}
		if inbound && !inID.MatchString(id) || !inbound && !outID.MatchString(id) {
			continue
		}
		modified, err := batchModTime(parent, name)
		if err != nil || now-modified <= int64(48*time.Hour/time.Millisecond) {
			continue
		}
		if partial == nil && hasReceipt(id) {
			continue
		}
		removeBatch(parent, name, inbound)
	}
}

func Prune(now int64, hasReceipt func(string) bool) {
	if hasReceipt == nil {
		return
	}
	if state, err := paths.StateDir(); err == nil {
		if root, err := openDirs(state, false, "attachments"); err == nil {
			pruneBatches(root, now, false, hasReceipt)
			root.Close()
		}
	}
	home, err := paths.Home()
	if err != nil {
		return
	}
	root, err := openDirs(home, false, "var", "attachments")
	if err != nil {
		return
	}
	defer root.Close()
	days, err := root.ReadDir(-1)
	if err != nil {
		return
	}
	for _, d := range days {
		if !d.IsDir() || !validDay(d.Name()) {
			continue
		}
		day, err := childDir(root, d.Name(), false)
		if err != nil {
			continue
		}
		pruneBatches(day, now, true, hasReceipt)
		day.Close()
		if strings.Compare(d.Name(), time.UnixMilli(now).Add(-48*time.Hour).Local().Format(time.DateOnly)) <= 0 {
			_ = unlinkChild(root, d.Name(), true)
		}
	}
}
