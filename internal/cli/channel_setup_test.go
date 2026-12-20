package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestChannelSetupRequiresTerminalAndNoArguments(t *testing.T) {
	e := testenv.New(t)
	for _, channel := range []string{"slack", "feishu"} {
		if rc, out, diag := invoke(t, "private-input", channel, "SeTuP"); rc != 1 || out != "" || !strings.Contains(diag, "terminal") || strings.Contains(diag, "private-input") {
			t.Fatal("non-terminal input not rejected safely")
		}
		if rc, out, diag := invoke(t, "", channel, "setup", "private-arg"); rc != 2 || out != "" || strings.Contains(diag, "private-arg") || !strings.Contains(diag, "setup") {
			t.Fatal("unsafe usage diagnostic")
		}
		if rc, out, _ := invoke(t, "", "help"); rc != 0 || !strings.Contains(out, channel+" setup") {
			t.Fatal("missing help")
		}
	}
	if _, err := os.Stat(e.CrossPingHome); !os.IsNotExist(err) {
		t.Fatal("noninteractive setup touched home")
	}
}
