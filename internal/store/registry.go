package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
)

// Liveness constants.
const (
	staleWithoutPID    = 6 * time.Hour
	startTimeTolerance = 2000 // ms
)

// now is the clock of the store, replaceable in tests.
var now = func() int64 { return time.Now().UnixMilli() }

func sessionFile(id string) (string, error) {
	if !ValidSessionID(id) {
		return "", fmt.Errorf("invalid session id %q", id)
	}
	dir, err := subdir("sessions")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".json"), nil
}

// Read returns the record of session id; ok is false for an invalid ID or a missing or unreadable
// record.
func Read(id string) (Session, bool) {
	path, err := sessionFile(id)
	if err != nil {
		return Session{}, false
	}
	var session Session
	if !ReadJSON(path, &session) || session.Session != id {
		return Session{}, false
	}
	return session, true
}

func listSessions() []Session {
	dir, err := subdir("sessions")
	if err != nil {
		return nil
	}
	var sessions []Session
	for _, name := range listJSON(dir) {
		var session Session
		if ReadJSON(filepath.Join(dir, name), &session) && ValidSessionID(session.Session) &&
			session.Session+".json" == name {
			sessions = append(sessions, session)
		}
	}
	return sessions
}

// appHost recognizes the Antigravity desktop app's agent host; tests replace it.
var appHost = proc.AppHost

// Live reports whether a session is online.
func Live(s Session) bool {
	if s.Provider == proc.ProviderChatGPT {
		return liveChatGPT(s)
	}
	if s.HostPID > 0 {
		if !proc.Alive(s.HostPID) {
			return false
		}
		started, startKnown := proc.StartTime(s.HostPID)
		if s.HostStartedAt > 0 && startKnown && abs(started-s.HostStartedAt) > startTimeTolerance {
			return false // the PID was reused, e.g. after a reboot
		}
		if s.HostName == proc.AppHostName {
			return s.Provider == proc.ProviderAgy && appHost(s.HostPID) // still the desktop app's agent host
		}
		if argv, ok := proc.Arguments(s.HostPID); ok && !proc.MatchesProvider(s.Provider, argv) {
			// A host matched through this process's environment (CROSS_PING_AGY_BIN) stays the same
			// program for callers without that environment: same PID, name and start time.
			if s.HostName == "" || s.HostStartedAt == 0 || !startKnown || proc.HostName(argv) != s.HostName {
				return false // the PID now belongs to another program
			}
		}
		return true
	}
	if now()-s.UpdatedAt >= staleWithoutPID.Milliseconds() {
		return false
	}
	if boot, err := proc.BootTime(); err == nil && s.UpdatedAt < boot {
		return false
	}
	return true
}

func abs(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

func registeredLive() []Session {
	var live []Session
	for _, session := range listSessions() {
		if Live(session) {
			live = append(live, session)
		}
	}
	return live
}

// Online returns the online sessions sorted by start time and removes the records of offline ones,
// re-checking under the sessions lock. Cleanup failures do not fail the listing.
func Online() ([]Session, error) {
	if _, err := subdir("sessions"); err != nil {
		return nil, err
	}
	var live []Session
	for _, session := range listSessions() {
		if Live(session) {
			if session.NoticeName == "" {
				session = withNoticeName(session)
			}
			live = append(live, session)
			continue
		}
		_ = removeIfOffline(session.Session)
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].StartedAt < live[j].StartedAt })
	return live, nil
}

// ChannelOnline also limits inbound routing, including requests that already
// know the address and never read the published directory.
func ChannelOnline() ([]Session, error) {
	rows, err := Online()
	var visible []Session
	for _, s := range rows {
		if s.Provider != proc.ProviderChatGPT {
			visible = append(visible, s)
		}
	}
	return visible, err
}

// withNoticeName gives an online record written before notice names existed its notice name, under
// the sessions lock, and returns the record; on failure it returns s unchanged.
func withNoticeName(s Session) Session {
	path, err := sessionFile(s.Session)
	if err != nil {
		return s
	}
	result := s
	WithLock("sessions", func() error {
		current, ok := Read(s.Session)
		if !ok || current.NoticeName != "" {
			if ok {
				result = current
			}
			return nil
		}
		current.NoticeName = noticeName(current, registeredLive())
		if err := WriteJSON(path, current); err != nil {
			return err
		}
		result = current
		return nil
	})
	return result
}

func removeIfOffline(id string) error {
	path, err := sessionFile(id)
	if err != nil {
		return err
	}
	return WithLock("sessions", func() error {
		if session, ok := Read(id); ok && Live(session) {
			return nil
		}
		return removeFile(path)
	})
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveSession deletes the record of session id under the sessions lock.
func RemoveSession(id string) error {
	path, err := sessionFile(id)
	if err != nil {
		return err
	}
	return WithLock("sessions", func() error { return removeFile(path) })
}

// Upsert registers or updates a session under the sessions lock and assigns its name on first
// registration.
func Upsert(r Registration) (Session, error) {
	path, err := sessionFile(r.ID)
	if err != nil {
		return Session{}, err
	}
	var result Session
	err = WithLock("sessions", func() error {
		session, exists := Read(r.ID)
		stamp := now()
		if !exists {
			session = Session{Session: r.ID, Ref: SessionRef(r.ID), StartedAt: stamp}
		}
		if r.Provider != "" {
			session.Provider = r.Provider
		}
		if r.HostPID > 1 {
			session.HostPID = r.HostPID
			session.HostStartedAt = 0
			if started, ok := proc.StartTime(r.HostPID); ok {
				session.HostStartedAt = started
			}
			session.HostName = ""
			if session.Provider == proc.ProviderAgy && appHost(r.HostPID) {
				session.HostName = proc.AppHostName
			} else if argv, ok := proc.Arguments(r.HostPID); ok && (session.Provider == proc.ProviderChatGPT || proc.MatchesProvider(session.Provider, argv)) {
				// Older readers verify unknown providers by host name and
				// start time. ChatGPT verifies the executor at MCP startup.
				session.HostName = proc.HostName(argv)
			}
		}
		if r.Cwd != "" {
			session.Cwd = r.Cwd
		}
		if r.Tty != "" {
			session.Tty = r.Tty
		}
		if r.Home != "" {
			session.Home = r.Home
		}
		if r.Status != "" {
			session.Status = r.Status
		}
		var live []Session
		if session.Name == "" || session.NoticeName == "" {
			live = registeredLive()
		}
		if session.Name == "" {
			if name, ok := NormalizeName(r.PreferredName); ok {
				session.Name, session.NameSource = customOrNumbered(name, r.ID, live), NameCustom
			} else {
				session.Name, session.NameSource = defaultName(r.Account, session.Provider, session.Cwd, r.ID, live), NameGenerated
			}
		}
		if session.NoticeName == "" {
			session.NoticeName = noticeName(session, live)
		}
		session.UpdatedAt = stamp
		if err := WriteJSON(path, session); err != nil {
			return err
		}
		result = session
		return nil
	})
	return result, err
}

// Rename gives a registered session a custom name that no other online session uses.
func Rename(id, requested string) (previous string, err error) {
	path, err := sessionFile(id)
	if err != nil {
		return "", err
	}
	err = WithLock("sessions", func() error {
		session, ok := Read(id)
		if !ok {
			return errors.New("This session isn't registered yet.")
		}
		name, valid := NormalizeName(requested)
		if !valid {
			return errors.New("Names may only contain lowercase letters, digits and . _ -, must start with a letter or digit, and be at most 40 characters.")
		}
		if holder := nameTaken(name, id, registeredLive()); holder != nil {
			return fmt.Errorf("The name %s is taken by %s [%s]; pick another.", name, holder.Name, holder.Ref)
		}
		previous = session.Name
		if session.NoticeName == "" {
			session.NoticeName = noticeName(session, registeredLive()) // from the name it had
		}
		session.Name, session.NameSource, session.UpdatedAt = name, NameCustom, now()
		return WriteJSON(path, session)
	})
	return previous, err
}

// Address is a local session's address, "name [ref]".
func (s Session) Address() string { return s.Name + " [" + s.Ref + "]" }

// listJSON returns the names of the *.json files in dir, sorted byte-wise; a missing directory has
// none.
func listJSON(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") && entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}
