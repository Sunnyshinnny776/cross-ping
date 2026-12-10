//go:build !windows

package setup

import "os"

func publishConfig(staged, target string, exists bool) error {
	return os.Rename(staged, target)
}
