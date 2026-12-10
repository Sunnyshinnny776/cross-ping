//go:build darwin || linux || windows

package attach

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

// StorageUsage totals logical file sizes under the two private attachment
// roots. Inspecting a missing root neither creates it nor changes permissions.
func StorageUsage() (Usage, error) {
	home, err := paths.Home()
	if err != nil {
		return Usage{}, err
	}
	state, err := paths.StateDir()
	if err != nil {
		return Usage{}, err
	}
	var u Usage
	if err = u.scanRoot(home, []string{"var", "attachments"}, []func(string) bool{validDay, inboundBatch, fileID.MatchString}); err != nil {
		return Usage{}, err
	}
	// If state is nested under home, traverse those managed components without
	// following links. An explicitly separate state has its own private root.
	root, dirs := state, []string{"attachments"}
	if rel, err := filepath.Rel(home, state); err == nil && filepath.IsLocal(rel) && rel != "." {
		root, dirs = home, append(strings.Split(rel, string(filepath.Separator)), "attachments")
	}
	if err = u.scanRoot(root, dirs, []func(string) bool{outboundBatch, outboundSlot}); err != nil {
		return Usage{}, err
	}
	return u, nil
}

func inboundBatch(name string) bool  { return validBatchName(name, true) }
func outboundBatch(name string) bool { return validBatchName(name, false) }

func validBatchName(name string, inbound bool) bool {
	if m := partialName.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	if inbound {
		return inID.MatchString(name)
	}
	return outID.MatchString(name)
}

func outboundSlot(name string) bool {
	i, err := strconv.Atoi(name)
	return err == nil && i >= 0 && i < MaxFiles && strconv.Itoa(i) == name
}

func (u *Usage) scanRoot(root string, components []string, levels []func(string) bool) error {
	dir, err := usageDir(nil, root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, c := range components {
		next, err := usageDir(dir, c)
		dir.Close()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		dir = next
	}
	defer dir.Close()
	return u.scanDir(dir, levels)
}

// Storage can change during a scan. Skip entries removed concurrently; real
// filesystem failures invalidate the result. Bound memory even for a long
// session with thousands of receipts.
func (u *Usage) scanDir(dir *os.File, levels []func(string) bool) error {
	found := false
	for {
		entries, err := dir.ReadDir(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if len(levels) > 0 {
				if !e.IsDir() || !levels[0](name) {
					continue
				}
				child, err := usageDir(dir, name)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return err
				}
				err = u.scanDir(child, levels[1:])
				child.Close()
				if err != nil {
					return err
				}
				continue
			}
			if !e.Type().IsRegular() || !validName(name) {
				continue
			}
			n, regular, err := usagePayload(dir, name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if !regular {
				continue
			}
			if found {
				return fmt.Errorf("unexpected extra attachment in %s", dir.Name())
			}
			found = true
			if n < 0 || n > math.MaxInt64-u.Bytes {
				return fmt.Errorf("invalid attachment size in %s", dir.Name())
			}
			u.Bytes += n
			u.Files++
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}
