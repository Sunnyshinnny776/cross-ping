package core

import (
	"fmt"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Five sends from one sender within one millisecond reach a Claude inbox and a woken Codex inbox in
// the order they were sent, through every local claim path.
func TestInboxOrderThroughSend(t *testing.T) {
	e, a, b := enabled(t)
	codexTarget(t, e, b)
	fakeCodex(t, queueFixture{})
	previous, stamp := now, now() // every send in one millisecond
	now = func() int64 { return stamp }
	t.Cleanup(func() { now = previous })

	for _, c := range []struct {
		from, to Party
		claim    func(string) (*store.Claim, []Message, error)
	}{
		{LocalParty(b), LocalParty(a), store.ClaimInbox},
		{LocalParty(a), LocalParty(b), func(id string) (*store.Claim, []Message, error) {
			claim, messages, _, _, err := store.ClaimCodexWakeTurn(id, CodexWakePrompt)
			return claim, messages, err
		}},
	} {
		var sent []string
		for i := 1; i <= 5; i++ {
			r, err := Send(SendRequest{From: c.from, To: c.to, Body: fmt.Sprintf("step %d", i), Summary: fmt.Sprintf("step %d", i)})
			if err != nil || r.Status != store.Pending {
				t.Fatalf("send %d = %+v, %v", i, r, err)
			}
			sent = append(sent, r.ID)
		}
		claim, messages, err := c.claim(c.to.Session)
		if err != nil || len(messages) != 5 {
			t.Fatalf("claim of %s = %d, %v", c.to.Provider, len(messages), err)
		}
		for i, m := range messages {
			if m.ID != sent[i] || m.Body != fmt.Sprintf("step %d", i+1) {
				t.Errorf("%s: position %d holds %s %q, want %s", c.to.Provider, i, m.ID, m.Body, sent[i])
			}
		}
		claim.Confirm(store.TransportPromptInject)
	}
}
