//go:build !windows

package store

import "os"

// replaceFile is rename(2), which replaces the target atomically for open readers too.
func replaceFile(from, to string) error { return os.Rename(from, to) }

// readStateFile is os.ReadFile.
func readStateFile(path string) ([]byte, error) { return os.ReadFile(path) }

// replacementCollision is false: a POSIX rename never keeps readers out.
func replacementCollision(error) bool { return false }
