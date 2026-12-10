//go:build !darwin

package core

// gitUsable: outside macOS any git found on PATH is run.
func gitUsable(string) bool { return true }
