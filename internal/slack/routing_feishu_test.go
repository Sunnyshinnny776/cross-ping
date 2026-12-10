package slack

import (
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// The Feishu worker settles its own posts; a Slack worker starting up must not.
func TestRecoverPostsLeavesFeishuReceipts(t *testing.T) {
	testenv.New(t)
	l := testLayout(t)
	selectStore(t, l)
	if err := store.SetEnabled(true, store.Options{Wake: false}); err != nil {
		t.Fatal(err)
	}
	local, err := store.Upsert(store.Registration{ID: "sid-a", Provider: "codex", Status: "idle", PreferredName: "reviewer", Cwd: l.home})
	if err != nil {
		t.Fatal(err)
	}
	remoteID := strings.Repeat("a", 40)
	posting := func(channel, key string) string {
		to := core.Party{Remote: true, Channel: channel, PeerKey: key, Host: "beta", Name: "reviewer", Provider: "claude", RemoteID: remoteID, Ref: digest(key + "/" + remoteID)[:6]}
		r, err := core.Send(core.SendRequest{From: core.LocalParty(local), To: to, Body: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = core.UpdateReceipt(r.ID, func(r *core.Receipt) { r.Posting = true }); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	feishu := posting(store.ChannelFeishu, "feishu/t1/cli_a/oc_1/ou_b")
	slackID := posting("", "T1/B1/C1/B2/U2")
	if err := recoverPosts(); err != nil {
		t.Fatal(err)
	}
	if r, _, _ := store.ReadReceipt(feishu); r.Status != store.Pending || !r.Posting {
		t.Fatalf("Feishu receipt settled by the Slack worker: %+v", r)
	}
	if r, _, _ := store.ReadReceipt(slackID); r.Status != store.Unconfirmed {
		t.Fatalf("Slack receipt not settled: %+v", r)
	}
}
