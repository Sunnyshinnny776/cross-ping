package store

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// replaceFile renames from over to through os.Root, which uses POSIX semantics where the volume
// supports them: the target is replaced even while readers that opened it with delete sharing still
// read the old content. Otherwise the standard library falls back to a classic rename.
func replaceFile(from, to string) error {
	if filepath.Dir(from) != filepath.Dir(to) {
		return os.Rename(from, to)
	}
	root, err := os.OpenRoot(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(from), filepath.Base(to))
}

// readStateFile reads path through os.Root, whose opens share read, write and delete, so a reader
// never blocks a POSIX-semantics replacement.
func readStateFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.Base(path))
}

// replacementCollision reports an open refused with a sharing violation, which a native NTFS run
// showed for readers racing MoveFileEx's replacement. Access denied stays a permission error.
func replacementCollision(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
