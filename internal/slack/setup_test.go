package slack

import (
	"io"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/channelsetup"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func setupForm(t *testing.T, answers ...string) *channelsetup.Form {
	var out strings.Builder
	t.Cleanup(func() {
		if strings.Contains(out.String(), "sentinel") {
			t.Error("credential disclosed")
		}
	})
	return &channelsetup.Form{Out: &out, Read: func(prompt string, hidden bool) (string, error) {
		out.WriteString(prompt)
		if len(answers) == 0 {
			return "", io.EOF
		}
		s := answers[0]
		answers = answers[1:]
		if strings.Contains(s, "sentinel") && !hidden {
			t.Fatal("visible credential input")
		}
		return s, nil
	}}
}

func TestSetupDiscoveryAndFixedPeers(t *testing.T) {
	testenv.New(t)
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-sentinel")
	var c config
	f := setupForm(t, "xapp-sentinel", "", "", "C1", "laptop", "", "y")
	if err := editConfig(t.Context(), f, &c); err != nil || !c.Enabled || c.BotToken != "" || c.Discovery.Name != "laptop" {
		t.Fatal("first setup", err)
	}
	t.Setenv("SLACK_APP_TOKEN", "xapp-sentinel-env")
	c.Agents = []Peer{{"legacy", "C2", "B2", "U2", false}}
	f = setupForm(t, "/env", "", "", "", "/clear", "", "", "y", "server", "C3", "B3", "U3", "", "")
	if err := editConfig(t.Context(), f, &c); err != nil || c.AppToken != "" || c.Discovery.Name != "" || !c.Enabled || len(c.Agents) != 2 || c.Agents[0].Bridge || !c.Agents[1].Bridge {
		t.Fatal("rerun lost settings", err)
	}
	f = setupForm(t, "", "", "n", "y", "", "", "", "")
	if err := editConfig(t.Context(), f, &c); err != nil || len(c.Agents) != 1 || c.Discovery != nil {
		t.Fatal("remove failed", err)
	}
}

func TestSetupRejectsMissingAndConflictingSlackValues(t *testing.T) {
	testenv.New(t)
	for _, args := range [][]string{
		{""},
		{"xapp-sentinel", ""},
		{"xapp-sentinel", "xoxb-sentinel", "", "bad", "alpha", "", ""},
		{"xapp-sentinel", "xoxb-sentinel", "n", "server", "C1", "B1", "", "", ""},
		{"xapp-sentinel", "xoxb-sentinel", "n", "server", "C1", "B1", "U1", "y", "other", "C1", "B1", "U2", "", ""},
		{"xapp-sentinel", "xoxb-sentinel", "n", "server", "C1", "B1", "U1", "y", "other", "C1", "B2", "U1", "", ""},
	} {
		if err := editConfig(t.Context(), setupForm(t, args...), &config{}); err == nil || err == io.EOF || strings.Contains(err.Error(), "sentinel") {
			t.Fatal("expected safe validation error", err)
		}
	}
}
