package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/setup"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestAgyStopAndGuard(t *testing.T) {
	e := testenv.New(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CROSS_PING_AGY_BIN", exe)
	setGuard := func(on bool) {
		t.Helper()
		if err := store.SetEnabled(true, store.Options{EditGuard: on}); err != nil {
			t.Fatal(err)
		}
	}
	setGuard(true)
	home := setup.Home{Provider: "agy", Path: e.Home, Name: "agy"}
	event := func(name, id string, fields map[string]any) string {
		t.Helper()
		fields["conversationId"] = id
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := agyHook(name, home, os.Getpid(), bytes.NewReader(data), &out, NotifyIdle); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	const editor = "editor"
	event("PreInvocation", editor, map[string]any{"cwd": e.Root})
	busy, ok := store.Read(editor)
	if !ok || busy.Status != store.StatusBusy {
		t.Fatal(busy)
	}
	holder, err := store.Upsert(store.Registration{ID: "holder", Provider: "claude", Cwd: e.Root, PreferredName: "holder"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddIdleSubscription(editor, "holder"); err != nil {
		t.Fatal(err)
	}
	if out := event("Stop", editor, map[string]any{"fullyIdle": false}); out != "" {
		t.Fatal(out)
	}
	if state, _ := store.Read(editor); state != busy || !store.HasIdleSubscriptions(editor) {
		t.Fatalf("partial stop changed state: %+v", state)
	}
	for _, p := range []map[string]any{{}, {"fullyIdle": true}} {
		event("PreInvocation", editor, map[string]any{})
		if out := event("Stop", editor, p); out != "" {
			t.Fatal(out)
		}
		if state, _ := store.Read(editor); state.Status != store.StatusIdle {
			t.Fatal(state)
		}
	}

	claim, messages, err := store.ClaimInbox(holder.Session)
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Abort()
	if len(messages) != 1 || !messages[0].From.System || messages[0].Body != core.IdleNotice(busy) || store.HasIdleSubscriptions(editor) {
		t.Fatalf("expected one consumed subscription and one notice, got %+v", messages)
	}
	event("PreInvocation", editor, map[string]any{})
	before, _ := store.Read(editor)
	for _, tc := range []struct{ name, field string }{
		{"edit_file", "Path"}, {"write_file", "Path"}, {"sed_file", "Path"},
		{"write_to_file", "TargetFile"}, {"replace_file_content", "FilePath"},
		{"multi_replace_file_content", "TargetFile"}, {"sed_file", "FilePath"},
	} {
		path := tc.name + "/" + tc.field + ".txt"
		if _, err := core.Reserve(holder, []string{path}, "editing together", nil); err != nil {
			t.Fatal(err)
		}
		call := func(tool string, args map[string]string) string {
			return event("PreToolUse", editor, map[string]any{"toolCall": map[string]any{"name": tool, "args": args}})
		}
		args := map[string]string{tc.field: filepath.Join(e.Root, path)}
		switch tc.name {
		case "edit_file":
			args["Target"], args["Replacement"] = "ORIGINAL", "UPDATED"
		case "write_file":
			args["Content"] = "new file contents"
		}
		if text := call(tc.name, map[string]string{"Path": "unreserved", "Target": path, "Replacement": path, "Content": path}); text != "" {
			t.Fatalf("%s treated file content as a path: %s", tc.name, text)
		}
		if text := call("view_file", args); text != "" {
			t.Fatal(text)
		}
		if text := call(tc.name, map[string]string{"TargetFile": "unreserved", "FilePath": path}); text != "" {
			t.Fatal(text)
		}
		setGuard(false)
		if text := call(tc.name, args); text != "" {
			t.Fatal(text)
		}
		setGuard(true)
		raw := call(tc.name, args)
		var reply map[string]string
		if err := json.Unmarshal([]byte(raw), &reply); err != nil || len(reply) != 2 || reply["decision"] != "deny" {
			t.Errorf("%s/%s: expected deny; got %q (%v)", tc.name, tc.field, raw, err)
			continue
		}
		for _, want := range []string{path, holder.Address(), "editing together", "retry", "send_message"} {
			if !strings.Contains(reply["reason"], want) {
				t.Fatalf("missing %q in %s", want, raw)
			}
		}
		if text := call(tc.name, args); text != "" {
			t.Fatal("retry", text)
		}
	}
	if s, _ := store.Read(editor); s != before {
		t.Fatalf("guard updated registration: %+v", s)
	}
	for _, name := range []string{"PreToolUse", "PostToolUse"} {
		if raw := event(name, "unregistered", map[string]any{}); raw != "" {
			t.Fatal(raw)
		}
		if _, ok := store.Read("unregistered"); ok {
			t.Fatal("registered on " + name)
		}
	}
}
