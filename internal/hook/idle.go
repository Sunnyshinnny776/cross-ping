package hook

import (
	"errors"
	"os"
	"os/exec"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// scheduleIdle launches the internal entry of the same executable. Nil stdio
// connects all three streams to the null device; the hook host can see EOF
// immediately, even when the worker waits for a slow Codex queue.
func scheduleIdle(id string) error {
	return startIdleWorker(id, os.Executable)
}

func startIdleWorker(id string, executable func() (string, error)) error {
	if !store.HasIdleSubscriptions(id) {
		return nil
	}
	bin, err := executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, "notify-idle", id)
	detachIdle(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// NotifyIdle is run by the detached worker. A cleanup error can accompany IDs
// already claimed by this worker; those IDs must still receive their notices.
func NotifyIdle(id string) error {
	return notifyIdle(id, core.TakeIdleSubscriptions)
}

func notifyIdle(id string, take func(string) ([]string, error)) error {
	if !store.Enabled() {
		return nil
	}
	target, ok := store.Read(id)
	if !ok {
		return nil
	}
	subscribers, err := take(id)
	if len(subscribers) == 0 {
		return err
	}
	return errors.Join(err, core.SendIdleNotices(target, subscribers))
}
