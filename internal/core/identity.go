package core

import (
	"errors"
	"os"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// ErrNoIdentity reports that the caller's session could not be determined without guessing.
var ErrNoIdentity = errors.New("the current session's identity is missing or ambiguous")

// IdentityError is a rejected explicit session ID; Reason is the text shown to the caller.
type IdentityError struct{ Reason string }

func (e *IdentityError) Error() string { return "Invalid session_id: " + e.Reason }

// Reasons of an IdentityError.
const (
	reasonNotOnline     = "It isn't a registered online session."
	reasonHostUnknown   = "This process's host can't be identified, so the session can't be verified as belonging to it."
	reasonDifferentHost = "It belongs to a different host process."
)

// hostOf detects the caller's host from its parent process; tests replace it.
var hostOf = func() (provider string, pid int, ok bool) { return proc.FindHost(os.Getppid()) }

// hostVariables are the session variables a host passes to its hooks and MCP servers.
var hostVariables = []struct{ name, provider string }{
	{"CODEX_THREAD_ID", proc.ProviderCodex},
	{"CLAUDE_CODE_SESSION_ID", proc.ProviderClaude},
}

// Identify returns the calling session. explicitID is the session ID the caller supplied, or nil. A
// rejected explicit ID returns an *IdentityError and is never retried with another layer; when no
// layer identifies the caller it returns ErrNoIdentity. Nothing is cached.
func Identify(explicitID *string) (store.Session, error) {
	provider, pid, hostFound := hostOf()
	if provider == proc.ProviderChatGPT {
		// Only a verified MCP call can identify an executor's conversation.
		return store.Session{}, ErrNoIdentity
	}
	if explicitID != nil {
		session, ok := store.Read(*explicitID)
		switch {
		case !store.ValidSessionID(*explicitID) || !ok || !store.Live(session):
			return store.Session{}, &IdentityError{reasonNotOnline}
		case !hostFound:
			return store.Session{}, &IdentityError{reasonHostUnknown}
		case session.Provider != provider || session.HostPID != pid:
			return store.Session{}, &IdentityError{reasonDifferentHost}
		}
		return session, nil
	}
	for _, variable := range hostVariables {
		if hostFound && variable.provider != provider {
			continue
		}
		id := os.Getenv(variable.name)
		if id == "" {
			continue
		}
		session, ok := store.Read(id)
		if !ok || !store.Live(session) || session.Provider != variable.provider ||
			(hostFound && session.HostPID != pid) {
			return store.Session{}, ErrNoIdentity // no fallback to the host match
		}
		return session, nil
	}
	if !hostFound {
		return store.Session{}, ErrNoIdentity
	}
	online, err := store.Online()
	if err != nil {
		return store.Session{}, err
	}
	var match *store.Session
	for index := range online {
		if online[index].Provider != provider || online[index].HostPID != pid {
			continue
		}
		if match != nil {
			return store.Session{}, ErrNoIdentity // several sessions share the host; never guess
		}
		match = &online[index]
	}
	if match == nil {
		return store.Session{}, ErrNoIdentity
	}
	return *match, nil
}
