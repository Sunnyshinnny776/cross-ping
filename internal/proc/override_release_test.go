//go:build !crossping_test

package proc

import (
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

// A release build ignores CROSS_PING_AGENT.
func TestHostOverrideIgnored(t *testing.T) {
	testenv.New(t)
	t.Setenv("CROSS_PING_AGENT", "codex:4242")
	if _, _, ok := hostOverride(); ok {
		t.Fatal("a release build must ignore CROSS_PING_AGENT")
	}
	if _, pid, ok := FindHost(1); ok && pid == 4242 {
		t.Fatal("FindHost used CROSS_PING_AGENT in a release build")
	}
}
