//go:build crossping_test

package proc

import (
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A crossping_test build honors CROSS_PING_AGENT.
func TestHostOverrideHonored(t *testing.T) {
	testenv.New(t)
	t.Setenv("CROSS_PING_AGENT", "codex:4242")
	if provider, pid, ok := FindHost(1); !ok || provider != ProviderCodex || pid != 4242 {
		t.Errorf("FindHost with CROSS_PING_AGENT = %s, %d, %v", provider, pid, ok)
	}
	for _, bad := range []string{"Codex:1", "gemini:2", "claude:", "claude:x", "claude:1:2"} {
		t.Setenv("CROSS_PING_AGENT", bad)
		if _, _, ok := hostOverride(); ok {
			t.Errorf("CROSS_PING_AGENT=%q should be ignored", bad)
		}
	}
}
