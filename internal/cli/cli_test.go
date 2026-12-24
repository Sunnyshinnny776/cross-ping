package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/attach"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func invoke(t *testing.T, input string, args ...string) (int, string, string) {
	t.Helper()
	var out, diag bytes.Buffer
	code := Run(t.Context(), "test-version", args, strings.NewReader(input), &out, &diag)
	return code, out.String(), diag.String()
}

func TestLocalHostEntries(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	for _, tc := range []struct {
		args     []string
		code     int
		contains string
	}{{nil, 2, "Usage:"}, {[]string{"--help"}, 0, "enable"}, {[]string{"--HELP"}, 0, "crossping"}, {[]string{"VeRsIoN"}, 0, "test-version"}, {[]string{"-v"}, 0, "test-version"}, {[]string{"unknown"}, 2, "Unknown command"}, {[]string{"enable", "--home", "unknown:" + e.Home}, 2, "invalid provider"}} {
		rc, out, diag := invoke(t, "", tc.args...)
		if rc != tc.code || !strings.Contains(out+diag, tc.contains) {
			t.Fatalf("%v: %d %s %s", tc.args, rc, out, diag)
		}
	}
	if store.Enabled() {
		t.Fatal("usage errors enabled runtime")
	}
	if rc, o, d := invoke(t, "", "enable", "--wake=off"); rc != 0 || !store.Enabled() {
		t.Fatalf("enable: %d %s %s", rc, o, d)
	}
	for _, file := range []string{filepath.Join(e.ClaudeConfigDir, "settings.json"), filepath.Join(e.CodexHome, "hooks.json")} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var cfg struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command     string
					Args        []string
					AsyncRewake bool
				}
			}
		}
		if err = json.Unmarshal(data, &cfg); err != nil || len(cfg.Hooks) != 5 {
			t.Fatalf("hooks in %s: %s %v", file, data, err)
		}
		for _, ev := range []string{"SessionStart", "UserPromptSubmit", "Stop", "SessionEnd", "PreToolUse"} {
			g := cfg.Hooks[ev]
			if len(g) != 1 || len(g[0].Hooks) != 1 || g[0].Hooks[0].AsyncRewake {
				t.Fatal(file, ev, string(data))
			}
			handler := g[0].Hooks[0]
			if runtime.GOOS == "windows" && file == filepath.Join(e.ClaudeConfigDir, "settings.json") {
				if !slices.Equal(handler.Args, []string{"hook", "--provider", "claude", "--managed-by", "cross-ping", "--agent-home", e.ClaudeConfigDir}) {
					t.Fatal(file, ev, handler)
				}
			} else if !strings.Contains(handler.Command, " hook --provider ") {
				t.Fatal(file, ev, handler)
			}

		}
	}
	req := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	rc, out, diag := invoke(t, req, "mcp")
	if rc != 0 {
		t.Fatal(diag)
	}
	var reply struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct{ Properties map[string]any }
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range reply.Result.Tools {
		names = append(names, tool.Name)
		if tool.Name == "send_message" && ((tool.InputSchema.Properties["attachments"] != nil) != attach.Supported || tool.InputSchema.Properties["notify_when_idle"] == nil) {
			t.Fatal(tool)
		}
	}
	slices.Sort(names)
	want := []string{"check_inbox", "list_agents", "list_reservations", "release_files", "reserve_files", "send_message", "set_name"}
	if attach.Supported {
		want = append(want, "save_attachments", "share_files")
		slices.Sort(want)
	}
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
	_, out, _ = invoke(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"share_files"}}`, "mcp")
	if strings.Contains(out, "unknown tool") == attach.Supported || !strings.Contains(out, `"isError":true`) {
		t.Fatal(out)
	}
	_, out, _ = invoke(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents"}}`, "mcp")
	if !strings.Contains(out, "No other sessions online.") {
		t.Fatal(out)
	}
	if rc, _, diag := invoke(t, "", "disable"); rc != 0 || store.Enabled() {
		t.Fatalf("disable: %d %s", rc, diag)
	}
	data, err := os.ReadFile(filepath.Join(e.ClaudeConfigDir, "settings.json"))
	if err != nil || bytes.Contains(data, []byte("cross-ping")) {
		t.Fatal(string(data), err)
	}
}

// The core created an ID, but failed to record the refusal. Only the
// diagnostic may be emitted.
func TestSendOutcomeError(t *testing.T) {
	e := testenv.New(t)
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("requires POSIX directory permissions")
	}
	if err := store.SetEnabled(true, store.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sender", "recipient"} {
		_, err := store.Upsert(store.Registration{ID: id, Provider: "claude", PreferredName: id, Status: store.StatusIdle})
		if err != nil {
			t.Fatal(err)
		}
	}
	lock, ok, err := store.TryLock("inbox-recipient")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	defer lock.Release()
	type outcome struct {
		code      int
		out, diag string
	}
	done := make(chan outcome, 1)
	go func() {
		rc, out, diag := invoke(t, "", "send", "--from", "sender", "recipient", "test")
		done <- outcome{rc, out, diag}
	}()
	sent := filepath.Join(e.StateDir, "sent")
	var id string
	if !testenv.Eventually(time.Second, func() bool {
		for _, r := range store.ListReceipts() {
			id = r.ID
			return true
		}
		return false
	}) {
		t.Fatal("receipt not created")
	}
	if err = store.RemoveSession("recipient"); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(sent, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(sent, 0700)
	lock.Release()
	r := <-done
	if r.code != 1 || r.out != "" || !strings.HasPrefix(r.diag, "Couldn't record the outcome of message "+id+": ") {
		t.Fatalf("%+v", r)
	}
}

func TestFirstHostPartialSetup(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	broken := filepath.Join(e.Home, "broken")
	if err := os.Mkdir(broken, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(broken, "settings.json")
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	rc, _, diag := invoke(t, "", "enable", "--home", "claude:"+broken)
	if rc != 1 || !strings.Contains(diag, "broken") || !store.Enabled() {
		t.Fatal(rc, diag, store.Enabled())
	}
	rc, _, diag = invoke(t, "", "disable")
	if rc != 1 || !strings.Contains(diag, "broken") || store.Enabled() {
		t.Fatal(rc, diag, store.Enabled())
	}
	data, err := os.ReadFile(filepath.Join(e.ClaudeConfigDir, "settings.json"))
	if err != nil || bytes.Contains(data, []byte("--managed-by")) {
		t.Fatal(string(data), err)
	}
	if err = os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if rc, _, diag := invoke(t, "", "disable"); rc != 0 {
		t.Fatal(diag)
	}
}

func TestStatusMetadata(t *testing.T) {
	e := testenv.New(t)
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	rc, out, d := invoke(t, "", "status")
	if rc != 0 || !strings.Contains(out, "Disabled") || !strings.Contains(out, e.StateDir) {
		t.Fatal(rc, out, d)
	}
	if rc, _, d := invoke(t, "", "enable"); rc != 0 {
		t.Fatal(d)
	}
	file := filepath.Join(e.CodexHome, "hooks.json")
	if runtime.GOOS == "windows" {
		file = filepath.Join(e.ClaudeConfigDir, "settings.json")
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(e.Root, "missing-bin.exe")
	var conf map[string]any
	if err = json.Unmarshal(content, &conf); err != nil {
		t.Fatal(err)
	}
	events := conf["hooks"].(map[string]any)
	group := events["SessionStart"].([]any)[0].(map[string]any)
	handler := group["hooks"].([]any)[0].(map[string]any)
	command := handler["command"].(string)
	changed := strings.Replace(command, bin, moved, 1)
	if changed == command {
		t.Fatal("expected native path in hooks", command)
	}
	handler["command"] = changed
	updated, err := json.Marshal(conf)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, updated, 0600); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"mold", "mid1", "mid2", "mid3", "mid4", "mid5"} {
		if err := store.CreateReceipt(store.Receipt{ID: id, Status: store.Pending, CreatedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	rc, out, d = invoke(t, "", "status")
	if rc != 0 || !strings.Contains(out, "Enabled") || !strings.Contains(out, "Rerun cross-ping enable") || !strings.Contains(out, moved) || strings.Contains(out, "mold") || strings.Index(out, "mid5") < 0 || strings.Index(out, "mid5") >= strings.Index(out, "mid1") {
		t.Fatal(rc, out, d)
	}
}

func TestSendOptionCasePreservesValues(t *testing.T) {
	for _, args := range [][]string{
		{"--FrOm=Sender.A", "Target.B [AbC123]", "Ping", "--FROM=KeepTHIS"},
		{"Target.B [AbC123]", "--FROM", "Sender.A", "Ping", "--FROM=KeepTHIS"},
	} {
		send, err := sendArgs(args)
		if err != nil || send.from != "Sender.A" || send.to != "Target.B [AbC123]" || send.body != "Ping --FROM=KeepTHIS" {
			t.Fatalf("sendArgs(%q) = %+v, %v", args, send, err)
		}
	}
}

func TestSendSummaryFlag(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want sendArguments
	}{
		{[]string{"--SuMmArY=Build report", "--from", "Sender", "Peer", "Detailed", "report"}, sendArguments{from: "Sender", to: "Peer", summary: "Build report", body: "Detailed report"}},
		{[]string{"--summary", "Build report", "Peer", "--from=Sender", "Details"}, sendArguments{from: "Sender", to: "Peer", summary: "Build report", body: "Details"}},
		{[]string{"Peer", "--summary", "literal body"}, sendArguments{to: "Peer", body: "--summary literal body", summary: "--summary literal body"}},
	} {
		got, err := sendArgs(tc.args)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%q: %+v %v", tc.args, got, err)
		}
	}
	for _, args := range [][]string{{"--summary"}, {"--summary=", "Peer", "hello"}, {"--summary", " ", "Peer", "hello"}, {"--summary=a", "--summary=b", "Peer", "hello"}, {"Peer", "first\nsecond"}, {"Peer", strings.Repeat("x", 81)}} {
		if _, err := sendArgs(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestAttachmentApprovalsAndFlags(t *testing.T) {
	e := testenv.New(t)
	if !attach.Supported {
		t.Skip("attachment snapshots unavailable")
	}
	t.Setenv("CROSS_PING_SKIP_MCP", "1")
	if err := os.Mkdir(filepath.Join(e.Home, ".gemini"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--approve", "--claude-allow", "--codex-approve", "--agy-allow"} {
		if rc, _, d := invoke(t, "", "enable", flag+"=send,share_files"); rc != 2 || !strings.Contains(d, "share_files") || store.Enabled() {
			t.Fatal(rc, d)
		}
	}
	if rc, _, d := invoke(t, "", "enable", "--approve=view,send,reserve,name", "--claude-allow", "send"); rc != 0 {
		t.Fatal(d)
	}
	opts := store.CurrentOptions()
	if !slices.Equal(opts.ClaudeAllow, []string{"send_message"}) || len(opts.AgyAllow) != 7 || len(opts.CodexApprove) != 7 {
		t.Fatal(opts)
	}
	for _, list := range [][]string{opts.ClaudeAllow, opts.AgyAllow, opts.CodexApprove} {
		if slices.Contains(list, "share_files") || slices.Contains(list, "save_attachments") {
			t.Fatal(list)
		}
	}
	for _, path := range []string{filepath.Join(e.ClaudeConfigDir, "settings.json"), filepath.Join(e.Home, ".gemini", "antigravity-cli", "settings.json")} {
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "send_message") || strings.Contains(string(data), "share_files") {
			t.Fatal(path, string(data), err)
		}
	}
	if rc, _, d := invoke(t, "", "configure", "--approve=send,share_files"); rc != 2 || !reflect.DeepEqual(opts, store.CurrentOptions()) {
		t.Fatal(rc, d)
	}
	if rc, _, d := invoke(t, "", "configure", "--approve=save_attachments"); rc != 0 || !slices.Equal(store.CurrentOptions().CodexApprove, []string{"save_attachments"}) {
		t.Fatal("explicit save approval", d)
	}
	got, err := sendArgs([]string{"--attach=first", "--from", "caller", "--attach", "second", "--summary", "File update", "peer"})
	if err != nil || got.body != "" || got.summary != "File update" || !slices.Equal(got.attachments, []string{"first", "second"}) {
		t.Fatal(got, err)
	}
	got, err = sendArgs([]string{"peer", "--attach", "literal"})
	if err != nil || len(got.attachments) != 0 || got.body != "--attach literal" {
		t.Fatal(got, err)
	}
	for _, args := range [][]string{{"--attach", "file", "peer"}, {"--attach=", "peer", "body"}, {"--external", "file", "peer", "body"}} {
		if _, err := sendArgs(args); err == nil {
			t.Fatal(args)
		}
	}
}

// The feishu command and its internal auto entry are dispatched to the Feishu adapter.
func TestFeishuDispatch(t *testing.T) {
	testenv.New(t)
	if rc, out, _ := invoke(t, "", "help"); rc != 0 || !strings.Contains(out, "feishu <start|stop|status|run|discover>") || !strings.Contains(out, "remote (Slack/Feishu) recipients") {
		t.Fatal(rc, out)
	}
	for _, args := range [][]string{{"feishu"}, {"feishu", "bogus"}, {"feishu-auto", "extra"}} {
		if rc, _, d := invoke(t, "", args...); rc != 2 || d == "" {
			t.Fatal(args, rc, d)
		}
	}
	if rc, out, d := invoke(t, "", "feishu", "STATUS"); rc == 2 || out+d == "" {
		t.Fatal("feishu status was not dispatched:", rc, out, d)
	}
}

func TestUpdateUsage(t *testing.T) {
	testenv.New(t)
	for _, args := range [][]string{{"update", "--force"}, {"update", "--check", "extra"}, {"update", "v0.1.0"}} {
		if rc, _, d := invoke(t, "", args...); rc != 2 || !strings.Contains(d, "update [--check]") {
			t.Fatal(rc, d)
		}
	}
	if rc, s, _ := invoke(t, "", "help"); rc != 0 || !strings.Contains(s, "update [--check]") {
		t.Fatal(rc, s)
	}
}
