package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/proc"
)

// ChatGPTGrant belongs to one executor lifetime, shared by its MCP processes.
// A host notification can invalidate it, but cannot choose or recover its value.
type ChatGPTGrant struct {
	PID        int    `json:"pid"`
	Started    int64  `json:"started"`
	Generation string `json:"generation"`
}

type chatGPTState struct {
	ChatGPTGrant
	OwnerRevision *uint64 `json:"ownerRevision,omitempty"`
}

func chatGPTGrants() (string, map[int]chatGPTState, error) {
	dir, err := subdir()
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "chatgpt.json")
	grants := make(map[int]chatGPTState)
	switch readRecord(path, &grants) {
	case recordOK, recordMissing:
		return path, grants, nil
	default:
		return "", nil, errors.New("cannot read ChatGPT grants")
	}
}

func (g ChatGPTGrant) running() bool {
	started, ok := proc.StartTime(g.PID)
	return ok && started > 0 && started == g.Started
}

// OpenChatGPT binds an initialized transport without registering a conversation.
func OpenChatGPT(pid int, started int64) (ChatGPTGrant, error) {
	g := ChatGPTGrant{PID: pid, Started: started}
	err := WithLock("chatgpt", func() error {
		if !Enabled() || !g.running() {
			return errors.New("ChatGPT executor unavailable")
		}
		path, grants, err := chatGPTGrants()
		if err != nil {
			return err
		}
		if old := grants[pid]; old.PID == pid && old.Started == started && len(old.Generation) == 32 {
			g = old.ChatGPTGrant
			return nil
		}
		for id, old := range grants {
			if !old.running() {
				delete(grants, id)
			}
		}
		g.Generation = randomHex(16)
		grants[pid] = chatGPTState{ChatGPTGrant: g}
		return WriteJSON(path, grants)
	})
	return g, err
}

func (g ChatGPTGrant) Current() bool {
	if !Enabled() || len(g.Generation) != 32 || !g.running() {
		return false
	}
	_, grants, err := chatGPTGrants()
	return err == nil && grants[g.PID].ChatGPTGrant == g
}

// An unexpected first revision on a new connection can invalidate an
// existing grant. Equal counters alone never establish identity.
func (g ChatGPTGrant) ObserveOwner(revision uint64) error {
	return WithLock("chatgpt", func() error {
		path, grants, err := chatGPTGrants()
		if err != nil {
			return err
		}
		state := grants[g.PID]
		if state.ChatGPTGrant != g {
			return errors.New("expired ChatGPT authorization")
		}
		if state.OwnerRevision != nil {
			if *state.OwnerRevision != revision {
				return errors.New("changed ChatGPT owner")
			}
			return nil
		}
		state.OwnerRevision = &revision
		grants[g.PID] = state
		return WriteJSON(path, grants)
	})
}

func (g ChatGPTGrant) prefix() string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("chatgpt\x00%d\x00%d\x00%s", g.PID, g.Started, g.Generation)))
	return fmt.Sprintf("chatgpt-%x-", sum[:16])
}

func (g ChatGPTGrant) owns(s Session) bool {
	return s.Provider == proc.ProviderChatGPT && g.PID == s.HostPID && g.Started == s.HostStartedAt && strings.HasPrefix(s.Session, g.prefix())
}

func liveChatGPT(s Session) bool {
	_, grants, err := chatGPTGrants()
	g := grants[s.HostPID]
	return err == nil && Enabled() && len(g.Generation) == 32 && g.owns(s) && g.running()
}

func (g ChatGPTGrant) Register(thread string) (Session, error) {
	var s Session
	err := WithLock("chatgpt", func() error {
		if !ValidSessionID(thread) || !g.Current() {
			return errors.New("invalid ChatGPT session or expired authorization")
		}
		prefix := g.prefix()
		id := prefix + fmt.Sprintf("%x", sha256.Sum256([]byte(prefix+thread)))
		var err error
		s, err = Upsert(Registration{ID: id, Provider: proc.ProviderChatGPT, HostPID: g.PID, Status: "recent"})
		return err
	})
	return s, err
}

// Revoke first makes all old addresses ineligible. Delayed notifications
// must never retire sessions created by a newer grant for the same PID.
func (g ChatGPTGrant) Revoke() error {
	err := WithLock("chatgpt", func() error {
		path, grants, err := chatGPTGrants()
		if err != nil || grants[g.PID].ChatGPTGrant != g {
			return err
		}
		delete(grants, g.PID)
		return WriteJSON(path, grants)
	})
	if err != nil {
		return err
	}
	for _, s := range listSessions() {
		if g.owns(s) {
			err = errors.Join(err, EndSession(s.Session))
		}
	}
	return err
}
