package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

func install(ctx context.Context, client *http.Client, path, version string, out io.Writer, command invoke) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular executable")
	}
	original, err := fileDigest(path)
	if err != nil {
		return err
	}
	name := assetName(version)
	base := releases + "/download/v" + version + "/"
	sums, err := fetch(ctx, client, base+"SHA256SUMS", 128<<10)
	if err != nil {
		return err
	}
	data, err := fetch(ctx, client, base+name, maxArchive)
	if err != nil {
		return err
	}
	if err = verify(sums, name, data); err != nil {
		return err
	}
	program, err := extract(data, runtime.GOOS == "windows")
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// A running older process can prevent removal of the backup on Windows.
	// Keep recovery files separate from the short-lived update lock.
	lock := path + ".update"
	if err = os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("cannot reserve update directory; check for an active or interrupted update: %w", err)
	}
	defer os.Remove(lock)
	work, err := os.MkdirTemp(filepath.Dir(path), ".cross-ping-update-")
	if err != nil {
		return err
	}
	defer os.Remove(work)
	staged := filepath.Join(work, filepath.Base(path))
	defer os.Remove(staged)
	if err = os.WriteFile(staged, program, 0600); err != nil {
		return err
	}
	if err = os.Chmod(staged, info.Mode().Perm()); err != nil {
		return err
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) || now.Mode() != info.Mode() {
		return errors.New("executable changed while downloading")
	}
	if h, err := fileDigest(path); err != nil || h != original {
		return errors.New("executable changed while downloading")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	backup := filepath.Join(work, "previous")
	if err = replace(path, staged, backup, runtime.GOOS == "windows"); err != nil {
		return err
	}
	actual, err := command(ctx, path, "version")
	if err != nil || actual != version {
		if rollback := os.Rename(backup, path); rollback != nil {
			return fmt.Errorf("new version check failed; restore %s manually: %w", backup, rollback)
		}
		return errors.New("new version check failed; restored the previous executable")
	}
	fmt.Fprintf(out, "Installed Cross Ping %s. Restart clients running Cross Ping MCP and any running Slack or Feishu workers. No sessions were stopped.\n", version)
	if err = os.Remove(backup); err != nil {
		fmt.Fprintf(out, "After old processes exit, remove %s and its empty parent directory.\n", backup)
	}
	if store.Enabled() {
		if _, err = command(ctx, path, "enable"); err != nil {
			return fmt.Errorf("updated, but refreshing integrations failed; review cross-ping status and retry cross-ping enable: %w", err)
		}
	} else {
		fmt.Fprintln(out, "Cross Ping remains disabled.")
	}
	return nil
}

// POSIX can atomically rename over a running binary. On Windows first
// move the running image aside, keeping it available for recovery.
func replace(path, staged, backup string, windows bool) error {
	if windows {
		if err := os.Rename(path, backup); err != nil {
			return err
		}
	} else if err := os.Link(path, backup); err != nil {
		return err
	}
	if err := os.Rename(staged, path); err != nil {
		if windows {
			if restore := os.Rename(backup, path); restore != nil {
				return fmt.Errorf("install failed (%v); restore %s manually: %w", err, backup, restore)
			}
		} else {
			os.Remove(backup)
		}
		return err
	}
	return nil
}
