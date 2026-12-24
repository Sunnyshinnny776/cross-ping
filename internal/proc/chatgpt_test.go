package proc

import "testing"

func TestChatGPTExecutor(t *testing.T) {
	image := "/Applications/Codex.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
	args := []string{image, "exec-server", "--remote", "--environment-id", "test"}
	if !chatGPTExecutor(image, args) {
		t.Fatal("desktop executor not recognized")
	}
	full := []string{image, "-c", "mode=test", "--enable", "feature", "-c", "other=test", "exec-server", "--concurrent-requests", "4", "--remote", "endpoint"}
	if !chatGPTExecutor(image, full) || chatGPTExecutor("/tmp/Codex.app"+image[len("/Applications/Codex.app"):], full) {
		t.Fatal("desktop image and leading options")
	}
	provider, pid, ok := findHost(17, func(int) (int, bool) { return 0, false }, func(int) ([]string, bool) { return full, true }, func(int) bool { return false })
	if !ok || provider != ProviderChatGPT || pid != 17 {
		t.Fatal("executor fell through to Codex")
	}
	for _, tt := range []struct {
		image string
		args  []string
	}{
		{"/tmp/codex", args}, {image, args[:2]}, {image, []string{image, "app-server", "--remote"}}, {image, []string{image, "exec", "exec-server", "--remote"}},
	} {
		if chatGPTExecutor(tt.image, tt.args) {
			t.Fatal("unverified executor accepted")
		}
	}
}
