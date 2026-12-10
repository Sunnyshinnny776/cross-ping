//go:build darwin && crossping_test

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sunnyshinnny776/cross-ping/internal/core"
	"github.com/Sunnyshinnny776/cross-ping/internal/store"
	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

type writeFunc func([]byte) (int, error)

func (f writeFunc) Write(p []byte) (int, error) { return f(p) }

func TestCodexWakePickup(t *testing.T) {
	const signal = "Cross Ping 有新消息"
	const handledNotice = "> **Cross Ping 接收提醒** · 此提醒已处理，当前无需操作。"
	for _, tc := range []struct {
		name, prompt, pickup string
		failFirst            bool
	}{
		{"signal with hook", signal, "hook", false},
		{"signal without hook", signal, "mcp", false},
		{"ordinary input", "please continue", "hook", false},
		{"failed hook recovered by MCP", signal, "hook", true},
		{"failed MCP recovered by ordinary input", "please continue", "mcp", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testenv.New(t)
			t.Setenv("CROSS_PING_SKIP_MCP", "1")
			if rc, _, d := invoke(t, "", "enable", "--wake=on"); rc != 0 {
				t.Fatal(d)
			}
			host := testenv.StartHost(t, e, "codex")
			t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(host.Process.Pid))
			home, err := filepath.EvalSymlinks(e.CodexHome)
			if err != nil {
				t.Fatal(err)
			}
			hookArgs := []string{"hook", "--provider", "codex", "--managed-by", "cross-ping", "--agent-home", home}
			const id = "codex-short-wake"
			start, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "session_id": id, "cwd": e.Home})
			if rc, out, d := invoke(t, string(start), hookArgs...); rc != 0 || d != "" || !strings.Contains(out, id) {
				t.Fatalf("start: %d %q %q", rc, out, d)
			}
			s, ok := store.Read(id)
			if !ok {
				t.Fatal("missing registration")
			}

			log := installShortWakeRecorder(t, e, id, home)
			msg := core.Message{From: core.Party{Session: "peer-id", Name: "reviewer", Ref: "123456"}, To: core.LocalParty(s), Body: "Review the import change.\nKeep the original file order."}
			sent, err := core.Send(core.SendRequest{From: msg.From, To: msg.To, Body: msg.Body})
			if err != nil || sent.Status != store.Pending || sent.Transport == nil || sent.Transport.Kind != store.TransportInbox || sent.NoWake || !sent.WakeRequested || sent.WakeRef != "example" {
				t.Fatalf("after queue: %+v, %v", sent, err)
			}
			msg.ID = sent.ID
			wire, err := os.ReadFile(log)
			if err != nil || string(wire) != core.CodexWakeText(msg)+"\n" {
				t.Fatalf("queue message = %q, %v", wire, err)
			}

			prompt, _ := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": id, "cwd": e.Home, "prompt": tc.prompt})
			mcp := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"check_inbox","arguments":{"session_id":"codex-short-wake"}}}`
			run := func(path string, out io.Writer) (int, string) {
				var diag bytes.Buffer
				input, args := string(prompt), hookArgs
				if path != "hook" {
					input, args = mcp, []string{"mcp"}
					if path == "mcp" && tc.prompt == signal {
						input = strings.Replace(mcp, `"session_id":`, `"wake_prompt":true,"session_id":`, 1)
					}
				}
				rc := Run(t.Context(), "test", args, strings.NewReader(input), out, &diag)
				return rc, diag.String()
			}
			readText := func(path string, out []byte) string {
				t.Helper()
				if path == "hook" {
					var v struct {
						HookSpecificOutput struct{ AdditionalContext string }
					}
					if err := json.Unmarshal(out, &v); err != nil {
						t.Fatal(err)
					}
					return v.HookSpecificOutput.AdditionalContext
				}
				var v struct {
					Result struct {
						IsError bool
						Content []struct{ Text string }
					}
				}
				if err := json.Unmarshal(out, &v); err != nil || v.Result.IsError || len(v.Result.Content) != 1 {
					t.Fatalf("MCP result %q, %v", out, err)
				}
				return v.Result.Content[0].Text
			}
			empty := func(path string) {
				t.Helper()
				var out bytes.Buffer
				if rc, d := run(path, &out); rc != 0 || d != "" {
					t.Fatal(rc, d)
				}
				text := readText(path, out.Bytes())
				wantAcknowledgement := tc.prompt == signal && (path == "hook" || path == "mcp")
				if path != "hook" && !wantAcknowledgement && text != "No new messages in the inbox." || path == "hook" && !strings.Contains(text, "session_id is "+id+".") {
					t.Fatal(text)
				}
				wantCount := 0
				if wantAcknowledgement {
					wantCount = 1
				}
				if strings.Contains(text, core.CodexInboxEmpty) != wantAcknowledgement || strings.Count(text, handledNotice) != wantCount {
					t.Fatalf("unexpected empty marker for %s/%s: %q", path, tc.prompt, text)
				}
				if strings.Contains(text, msg.ID) || strings.Contains(text, msg.Body) || strings.Contains(text, core.UserUpdateGuidance) {
					t.Fatalf("duplicate notice input: %q", text)
				}
			}
			first, other := tc.pickup, "mcp"
			if first == "mcp" {
				other = "hook"
			}
			if tc.failFirst {
				rc, d := run(first, writeFunc(func([]byte) (int, error) { return 0, io.ErrClosedPipe }))
				if d == "" || first == "hook" && rc != 0 || first == "mcp" && rc != 1 {
					t.Fatal(rc, d)
				}
				r, ok, err := store.ReadReceipt(msg.ID)
				if err != nil || !ok || r.Status != store.Pending || store.PendingCount(id) != 1 {
					t.Fatal(r, ok, err)
				}
				first, other = other, first
			}
			var out bytes.Buffer
			rc, d := run(first, writeFunc(func(p []byte) (int, error) {
				// While the successful consumer is still writing, its rival
				// cannot claim the same ID or confirm it early.
				if first == "hook" && !tc.failFirst {
					empty("manual-mcp")
				}
				if first == "mcp" && tc.prompt == signal {
					var rival bytes.Buffer
					_, diag := run("hook", &rival)
					if diag == "" && strings.Contains(rival.String(), core.CodexInboxEmpty) {
						t.Fatal("contended inbox was marked empty")
					}
				}
				r, ok, err := store.ReadReceipt(msg.ID)
				if err != nil || !ok || r.Status != store.Pending {
					t.Fatal(r, ok, err)
				}
				return out.Write(p)
			}))
			if rc != 0 || d != "" {
				t.Fatal(rc, d)
			}
			text := readText(first, out.Bytes())
			if strings.Contains(text, handledNotice) || strings.Contains(text, core.CodexInboxEmpty) || strings.Count(text, "id="+msg.ID) != 1 || !strings.HasSuffix(text, core.FormatEnvelope(msg)) {
				t.Fatal(text)
			}
			wantKind := store.TransportCheckInbox
			if first == "hook" {
				wantKind = store.TransportPromptInject
				if strings.Count(text, core.NoticeReminder) != 1 || strings.Contains(text, core.UserUpdateGuidance) {
					t.Fatal("missing or repeated hook notice reminder")
				}
			}
			r, ok, err := store.ReadReceipt(msg.ID)
			if err != nil || !ok || r.Status != store.Delivered || r.Transport == nil || r.Transport.Kind != wantKind || !r.WakeRequested || r.WakeRef != "example" {
				t.Fatal(r, ok, err)
			}
			empty(other)
			empty(first)
			after, _, err := store.ReadReceipt(msg.ID)
			if err != nil || !reflect.DeepEqual(after, r) || store.PendingCount(id) != 0 {
				t.Fatal("receipt changed after confirmation", after, err)
			}
		})
	}
}

func TestSenderSummaryPickup(t *testing.T) {
	for _, path := range []string{"hook", "mcp"} {
		for _, early := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/first-already-read=%t", path, early), func(t *testing.T) {
				e := testenv.New(t)
				t.Setenv("CROSS_PING_SKIP_MCP", "1")
				if rc, _, d := invoke(t, "", "enable", "--wake=on"); rc != 0 {
					t.Fatal(d)
				}
				host := testenv.StartHost(t, e, "codex")
				t.Setenv("CROSS_PING_AGENT", "codex:"+strconv.Itoa(host.Process.Pid))
				home, err := filepath.EvalSymlinks(e.CodexHome)
				if err != nil {
					t.Fatal(err)
				}
				id := "summary-recipient"
				hookArgs := []string{"hook", "--provider", "codex", "--managed-by", "cross-ping", "--agent-home", home}
				input := func(event, prompt string) string {
					v, _ := json.Marshal(map[string]string{"hook_event_name": event, "session_id": id, "cwd": e.Home, "prompt": prompt})
					return string(v)
				}
				if rc, o, d := invoke(t, input("SessionStart", ""), hookArgs...); rc != 0 || d != "" || !strings.Contains(o, id) {
					t.Fatal(rc, o, d)
				}
				target, _ := store.Read(id)
				log := installShortWakeRecorder(t, e, id, home)
				const topic = "Review the migration plan"
				const skipped = "without a second receive notice (covered by Codex queue): "
				const displayed = "Show one receive notice for each of these envelopes: "
				send := func(body string) core.Message {
					t.Helper()
					msg := core.Message{From: core.Party{Session: "peer", Name: "reviewer", Ref: "123456", Provider: "claude", NoticeName: "snow"}, To: core.LocalParty(target), Body: body, Summary: topic}
					r, err := core.Send(core.SendRequest{From: msg.From, To: msg.To, Body: body, Summary: topic})
					if err != nil || r.Summary != topic {
						t.Fatal(r, err)
					}
					msg.ID = r.ID
					return msg
				}
				pick := func(method, prompt string, writer io.Writer) string {
					t.Helper()
					args, data := hookArgs, input("UserPromptSubmit", prompt)
					if method != "hook" {
						a := map[string]any{"session_id": id}
						if method == "mcp" {
							a["wake_prompt"] = true
							a["wake_text"] = prompt
						}
						wire, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "check_inbox", "arguments": a}})
						args, data = []string{"mcp"}, string(wire)
					}
					var diag bytes.Buffer
					Run(t.Context(), "test", args, strings.NewReader(data), writer, &diag)
					return diag.String()
				}
				read := func(method, prompt string) string {
					t.Helper()
					var out bytes.Buffer
					if d := pick(method, prompt, &out); d != "" {
						t.Fatal(d)
					}
					var v struct {
						HookSpecificOutput struct{ AdditionalContext string }
						Result             struct {
							Content []struct{ Text string }
							IsError bool
						}
					}
					if err := json.Unmarshal(out.Bytes(), &v); err != nil || v.Result.IsError {
						t.Fatal(out.String(), err)
					}
					if method == "hook" {
						return v.HookSpecificOutput.AdditionalContext
					}
					if len(v.Result.Content) != 1 {
						t.Fatal(out.String())
					}
					return v.Result.Content[0].Text
				}
				first := send("First private body")
				if early {
					method := "manual"
					if path == "hook" {
						method = "hook"
					}
					got := read(method, "ordinary user input")
					if !strings.Contains(got, topic) || !strings.Contains(got, first.Body) || !strings.Contains(got, skipped+first.ID) {
						t.Fatal(got)
					}
				}
				second := send("Second private body")
				wire, err := os.ReadFile(log)
				prompt := strings.TrimSuffix(string(wire), "\n")
				if err != nil || prompt != "Cross Ping 接收提醒 · claude · snow: "+first.Summary || strings.Contains(prompt, "private body") {
					t.Fatal(prompt, err)
				}
				if !early {
					if d := pick(path, prompt, shortOutput{}); d == "" {
						t.Fatal("missing output error")
					}
					if r, _, _ := store.ReadReceipt(first.ID); r.Status != store.Pending {
						t.Fatal(r)
					}
				}
				text := read(path, prompt)
				if !strings.Contains(text, displayed+second.ID) || strings.Contains(text, skipped+second.ID) || !strings.Contains(text, second.Body) || !strings.Contains(text, topic) {
					t.Fatal(text)
				}
				if !early && (!strings.Contains(text, first.Body) || !strings.Contains(text, skipped+first.ID)) {
					t.Fatal(text)
				}
				if early && strings.Contains(text, first.Body) {
					t.Fatal(text)
				}
				empty := read(path, prompt)
				if !strings.Contains(empty, "silent") || strings.Contains(empty, "此提醒已处理") || strings.Contains(empty, topic) {
					t.Fatal(empty)
				}
				for _, m := range []core.Message{first, second} {
					r, ok, err := store.ReadReceipt(m.ID)
					if err != nil || !ok || r.Status != store.Delivered {
						t.Fatal(r, err)
					}
				}
				if early {
					// A queued turn from the previous binary can arrive after upgrade.
					if rc, _, d := invoke(t, "", "configure", "--wake=off"); rc != 0 {
						t.Fatal(d)
					}
					old := send("Body for the previous wake format")
					previous := core.CodexWakeLabel + " · " + core.Address(old.From) + "：" + old.Summary
					generation, shared, err := store.BeginCodexWake(target, time.Now().Add(time.Minute).UnixMilli(), old.ID, previous)
					if err != nil || shared {
						t.Fatal(shared, err)
					}
					if err = store.FinishCodexWake(id, generation, true, "old-ref"); err != nil {
						t.Fatal(err)
					}
					got := read(path, previous)
					if !strings.Contains(got, skipped+old.ID) || !strings.Contains(got, old.Body) || !strings.Contains(got, "Display name for notices: claude · snow") || !strings.Contains(got, `Reply: send_message(to="reviewer [123456]")`) {
						t.Fatal(got)
					}
					if _, pending := store.ReadCodexWake(id); pending {
						t.Fatal("previous-format marker remains")
					}
				}
				if !early {
					// A failed or timed-out queue call has no confirmed display.
					// Ordinary hook/MCP pickup must keep its notice even for the same topic.
					if path == "hook" {
						t.Setenv("CROSS_PING_CODEX_BIN", testenv.Script(t, "", "codex", "exec /bin/sleep 2"))
						t.Setenv("CROSS_PING_QUEUE_TIMEOUT_SECONDS", "0.05")
					} else {
						t.Setenv("CROSS_PING_CODEX_BIN", filepath.Join(e.Root, "missing-codex"))
					}
					unproven := send("Unconfirmed wake body")
					r, ok, err := store.ReadReceipt(unproven.ID)
					wantReason := store.ReasonCodexMissing
					if path == "hook" {
						wantReason = store.ReasonCodexQueueTimeout
					}
					if err != nil || !ok || r.WakeRequested || r.WakeShared || r.ReasonCode != wantReason {
						t.Fatal(r, err)
					}
					ordinary := path
					if path == "mcp" {
						ordinary = "manual"
					}
					got := read(ordinary, "ordinary input")
					if !strings.Contains(got, displayed+unproven.ID) || !strings.Contains(got, unproven.Body) || strings.Contains(got, skipped) {
						t.Fatal(got)
					}
				}
			})
		}
	}
}
