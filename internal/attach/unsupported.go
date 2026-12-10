//go:build !darwin && !linux && !windows

package attach

import "io"

func Snapshot(SnapshotRequest) ([]SnapshotFile, error) { return nil, errUnsupported }
func Prune(int64, func(string) bool)                   {}

const Supported = false

func ReadSnapshot(string, int, string, int64) ([]byte, error) { return nil, errUnsupported }
func SaveDownloads(string, string, []Download, func(string) (io.ReadCloser, error)) ([]string, error) {
	return nil, errUnsupported
}

func DiscardDownloads(string, string) {}

func SaveToWorkspace(string, string, []string) ([]string, error) { return nil, errUnsupported }

func StorageUsage() (Usage, error) { return Usage{}, errUnsupported }
