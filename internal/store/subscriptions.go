package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

const subscriptionsDir = "subscriptions"

type subscription struct {
	Subscriber string `json:"subscriber"`
	CreatedAt  int64  `json:"createdAt"`
}

// AddIdleSubscription subscribes subscriber once to the next idle transition of target.
func AddIdleSubscription(target, subscriber string) error {
	if !ValidSessionID(target) || !ValidSessionID(subscriber) {
		return fmt.Errorf("invalid session id")
	}
	dir, err := subdir(subscriptionsDir, target)
	if err != nil {
		return err
	}
	return WriteJSON(filepath.Join(dir, subscriber+".json"), subscription{subscriber, now()})
}

// HasIdleSubscriptions reports whether target has subscribers, without a lock.
func HasIdleSubscriptions(target string) bool {
	if !ValidSessionID(target) {
		return false
	}
	root, err := paths.StateDir()
	if err != nil {
		return false
	}
	return len(listJSON(filepath.Join(root, subscriptionsDir, target))) > 0
}

// TakeIdleSubscriptions takes the subscriptions of target: each file is renamed to <file>.taken,
// read and deleted, so each subscription is taken by exactly one caller. A taken subscription is
// returned even when deleting its .taken file fails (the sweep removes it later), so its subscriber
// is still notified; the deletion errors are returned alongside.
func TakeIdleSubscriptions(target string) ([]string, error) {
	if !ValidSessionID(target) {
		return nil, fmt.Errorf("invalid session id %q", target)
	}
	root, err := paths.StateDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, subscriptionsDir, target)
	var subscribers []string
	var errs []error
	for _, name := range listJSON(dir) {
		file := filepath.Join(dir, name)
		taken := file + ".taken"
		if os.Rename(file, taken) != nil {
			continue // another caller took it
		}
		var entry subscription
		if ReadJSON(taken, &entry) && ValidSessionID(entry.Subscriber) {
			subscribers = append(subscribers, entry.Subscriber)
		}
		errs = append(errs, removeFile(taken))
	}
	return subscribers, errors.Join(errs...)
}

func clearSubscriptions(target string) {
	root, err := paths.StateDir()
	if err != nil || !ValidSessionID(target) {
		return
	}
	dir := filepath.Join(root, subscriptionsDir, target)
	for _, name := range listJSON(dir) {
		removeFile(filepath.Join(dir, name))
	}
	os.Remove(dir)
}

// Watcher ownership.

func ownerFile(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	dir, err := subdir("locks")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "watch-"+id+".owner"), nil
}

type watcherOwner struct {
	Token string `json:"token"`
}

// ClaimWatcher makes the caller the watcher of session id and returns its new token.
func ClaimWatcher(id string) (token string, err error) {
	path, err := ownerFile(id)
	if err != nil {
		return "", err
	}
	token = randomHex(8)
	return token, WriteJSON(path, watcherOwner{token})
}

// WatcherOwned reports whether token still owns the watcher of session id.
func WatcherOwned(id, token string) bool {
	path, err := ownerFile(id)
	if err != nil {
		return false
	}
	var owner watcherOwner
	return ReadJSON(path, &owner) && owner.Token == token && token != ""
}

// DropWatcher deletes the watcher ownership of session id.
func DropWatcher(id string) {
	if path, err := ownerFile(id); err == nil {
		removeFile(path)
	}
}
