// Package paths resolves and prepares cross-ping's home and state directories.
package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// Home returns CROSS_PING_HOME, else <user home>/.cross-ping, as an absolute path. It does not
// create it.
func Home() (string, error) {
	if dir := os.Getenv("CROSS_PING_HOME"); dir != "" {
		return absolute(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("can't determine the home directory: %w", err)
	}
	return absolute(filepath.Join(home, ".cross-ping"))
}

// StateDir returns CROSS_PING_STATE_DIR, else <home>/state, as an absolute path. No other variable
// selects it. It does not create it.
func StateDir() (string, error) {
	if dir := os.Getenv("CROSS_PING_STATE_DIR"); dir != "" {
		return absolute(dir)
	}
	home, err := Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "state"), nil
}

func absolute(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("can't resolve %s: %w", dir, err)
	}
	return abs, nil
}

func notDirectory(dir string) error {
	return fmt.Errorf("%s isn't a regular directory.", dir)
}

func notOwned(dir string) error {
	return fmt.Errorf("%s isn't owned by the current user.", dir)
}
