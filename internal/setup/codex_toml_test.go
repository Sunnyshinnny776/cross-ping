package setup

import (
	"strings"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

const server = "[mcp_servers.cross-ping]\ncommand = \"/opt/bin/cross-ping\"\nargs = [\"mcp\"]"
const approved = server + "\n\n[mcp_servers.cross-ping.tools.list_agents]\napproval_mode = \"approve\""

func TestCodexRepairRequiresVerifiedOriginal(t *testing.T) {
	testenv.New(t)
	const extra = "\n[mcp_servers.cross-ping.tools.send_message]\napproval_mode = \"approve\"\n"
	const footer = "# cross-ping separator="
	base, err := setCodexBlock("[user]\nvalue = 1", approved)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(base, footer, extra+footer, 1)
	original, tools := codexApprovalRepair(changed)
	if strings.Join(tools, ",") != "list_agents,send_message" || original != base {
		t.Fatal("did not recover the checked declaration")
	}
	crlf, err := setCodexBlock("[user]\r\nvalue = 1", approved)
	if err != nil {
		t.Fatal(err)
	}
	if restored, _ := codexApprovalRepair(strings.Replace(crlf, footer, strings.ReplaceAll(extra, "\n", "\r\n")+footer, 1)); restored != crlf {
		t.Fatal("CRLF block was not restored")
	}
	for _, doc := range []string{
		strings.ReplaceAll(changed, "\n", "\r\n"),
		strings.Replace(changed, "/opt/bin", "/other", 1),
		strings.Replace(changed, "send_message", "share_files", 1),
		strings.Replace(changed, "send_message", "unknown", 1),
		strings.Replace(changed, "send_message", "list_agents", 1),
		strings.Replace(changed, footer, "extra = 1\n"+footer, 1),
		strings.Replace(changed, footer, extra+footer, 1),
		strings.Replace(changed, "sha256=", "sha256=0", 1),
		strings.Replace(changed, extra, strings.Replace(extra, "approve", "ask", 1), 1),
		base + extra + "other = 2\n",
		base + strings.Replace(extra, "approval_mode", "# user comment\napproval_mode", 1),
		server + extra,
	} {
		if _, tools := codexApprovalRepair(doc); tools != nil {
			t.Fatalf("unexpected repair of %q", doc)
		}
	}
}

func TestCodexBlockRoundTrip(t *testing.T) {
	testenv.New(t)
	for _, tc := range []struct{ name, doc string }{
		{"empty", ""}, {"no newline", "n = 1"}, {"one newline", "n = 1\n"},
		{"two newlines", "n = 1\n\n"}, {"many newlines", "n = 1\n\n\n"},
		{"CRLF", "n = 1\r\n# keep\r\n"}, {"CRLF missing final newline", "n = 1\r\nx = 2"},
		{"foreign headers", "['mcp_servers'.other]\ncommand = \"cross-ping\"\n[mcp_servers]\nother2 = {name = 'cross-ping'}\n"},
		{"array with comments", "commands = [\n# >>> cross-ping >>>\n'[mcp_servers.cross-ping]',\n# <<< cross-ping <<<\n]\n"},
		{"multiline basic", "notes = \"\"\"\n" + blockStart + "\n[mcp_servers.cross-ping]\n" + blockEnd + "\n\"\"\"\"\n"},
		{"multiline literal", "notes = '''\n" + blockStart + "\n[mcp_servers.cross-ping]\n" + blockEnd + "\n''''\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed, err := setCodexBlock(tc.doc, server)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(installed, tc.doc) {
				t.Fatalf("prefix changed: %q", installed)
			}
			nl := "\n"
			if strings.Contains(tc.doc, "\r\n") {
				nl = "\r\n"
			}
			if !strings.Contains(installed, blockStart+nl+serverHeader+nl) {
				t.Fatal("expected owned table after start marker")
			}
			again, err := setCodexBlock(installed, server)
			if err != nil || again != installed {
				t.Fatalf("repeat install: %v", err)
			}
			added := nl + "[user.added]" + nl + "x = 2" + nl
			changed, err := setCodexBlock(installed+added, approved)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(changed, "approval_mode") || !strings.HasSuffix(changed, added) {
				t.Fatal("update lost approval or suffix")
			}
			removed, err := setCodexBlock(changed, "")
			if err != nil || removed != tc.doc+added {
				t.Fatalf("round trip = %q, %v", removed, err)
			}
			unchanged, err := setCodexBlock(tc.doc, "")
			if err != nil || unchanged != tc.doc {
				t.Fatalf("absent block: %q, %v", unchanged, err)
			}
		})
	}
}

func TestCodexBlockConflicts(t *testing.T) {
	testenv.New(t)
	installed, err := setCodexBlock("x = 42", server)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, doc, next string }{
		{"extra start", installed + "\n" + blockStart + "\n", approved},
		{"extra end", installed + "\n" + blockEnd + "\n", ""},
		{"second block", installed + "\n" + installed, ""},
		{"bad start", blockStart + "\n" + server, ""},
		{"changed owned value", strings.Replace(installed, "/opt/bin", "/moved", 1), ""},
		{"edited start marker", strings.Replace(installed, blockStart, " "+blockStart, 1), ""},
		{"edited end marker", strings.Replace(installed, blockEnd, blockEnd+" ", 1), ""},
		{"foreign server during uninstall", installed + "[mcp_servers.cross-ping]\n", ""},
		{"missing separator", strings.Replace(installed, "42\n\n", "42\n", 1), ""},
		{"foreign header", server, server},
		{"quoted header", `['mcp_servers'."cross\u002dping".env]`, server},
		{"dotted assignment", `mcp_servers.'cross-ping'.command = "x"`, server},
		{"inline assignment", `mcp_servers = { "cross-ping" = {} }`, server},
		{"sealed namespace", `mcp_servers = { "other" = {} }`, server},
		{"parent table", "[mcp_servers]\n'cross-ping'.command = 'x'\n", server},
		{"header after block", installed + "[mcp_servers.cross-ping.env]\n", approved},
		{"bare assignment body", "", "command = 'no table'"},
		{"foreign generated table", "", server + "\n[unrelated]"},
		{"marker in payload", "", server + "\n" + blockEnd},
		{"incomplete literal", "x = '''hello", server},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := setCodexBlock(tc.doc, tc.next)
			if err == nil || out != "" {
				t.Fatalf("returned %q, %v", out, err)
			}
		})
	}
}

func TestCodexHostAddsTablesBeforeFooter(t *testing.T) {
	original := "# user fixture\r\n"
	installed, err := setCodexBlock(original, server)
	if err != nil {
		t.Fatal(err)
	}
	foreign := "\n[tui]\nscreen_reader_detection_done = true\n\n[hooks.state.'test']\ntrusted_hash = '1234'\n"
	normalized := strings.ReplaceAll(installed, "\r\n", "\n")
	changed := strings.Replace(normalized, "# cross-ping separator=", foreign+"# cross-ping separator=", 1)
	for _, tc := range []struct{ doc, want string }{
		{normalized, "# user fixture\n"},
		{changed, "# user fixture\n" + foreign},
	} {
		for _, next := range []string{"", approved} {
			got, err := setCodexBlock(tc.doc, next)
			if err != nil {
				t.Fatal(err)
			}
			if next != "" {
				got, err = setCodexBlock(got, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if got != tc.want {
				t.Fatalf("after removal: got %q, want %q", got, tc.want)
			}
		}
	}
	for _, bad := range []string{
		strings.Replace(changed, "/opt/bin", "/changed", 1),
		strings.Replace(changed, "[tui]", "[mcp_servers.cross-ping.other]", 1),
	} {
		if _, err := setCodexBlock(bad, ""); err == nil {
			t.Fatal("removed edited declaration")
		}
	}
}

// The Codex App can write its whole configuration inside the markers of a
// block that opens an otherwise empty config.toml: a root key between the
// start marker and the server table, and its tables before the footer. The
// fixture has the shape Codex leaves on Windows; its footer is a literal, so that
// a change of the checksum format shows up here.
const (
	hostOwned = "[mcp_servers.cross-ping]\n" +
		"command = 'C:\\Users\\me\\AppData\\Local\\cross-ping\\cross-ping.exe'\n" +
		"args = [\"mcp\"]\n\n" +
		"[mcp_servers.cross-ping.env]\n" +
		"CROSS_PING_CODEX_BIN = 'C:\\Tools\\codex\\codex.exe'\n"
	hostFooter  = "# cross-ping separator=0 sha256=6fcef23bdd4fb3bb6e8f96a17f46ae1dbb71a6ede1dc8f4c0ae8e86158916c51"
	hostLeading = "notify = [ \"C:\\\\Program Files\\\\codex-computer-use.exe\", \"turn-ended\" ]\n"
	hostTrailer = "\n[mcp_servers.node_repl]\nargs = []\nstartup_timeout_sec = 120\n\n" +
		"[projects.'C:\\Users\\me\\project']\ntrust_level = \"trusted\"\n\n" +
		"[hooks.state.'C:\\Users\\me\\.codex\\hooks.json:stop:0:0']\ntrusted_hash = \"sha256:91e3\"\n\n" +
		"[tui]\nscreen_reader_detection_done = true\n"
)

func TestCodexHostWritesInsideBlockOpeningFile(t *testing.T) {
	if got := blockFooter("", hostOwned); got != hostFooter {
		t.Fatalf("fixture footer %q", got)
	}
	foreignTable := "[foo]\nx = 1\n\n"
	for _, tc := range []struct{ name, leading, nl string }{
		{"root key, LF", hostLeading, "\n"},
		{"root key, CRLF", hostLeading, "\r\n"},
		{"root key and a foreign table", hostLeading + foreignTable, "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			crlf := func(s string) string { return strings.ReplaceAll(s, "\n", tc.nl) }
			footer := hostFooter
			if tc.nl != "\n" {
				footer = blockFooter("", crlf(hostOwned))
			}
			doc := crlf(blockStart+"\n"+tc.leading+hostOwned+hostTrailer) + footer + crlf("\n"+blockEnd+"\n")
			foreign := crlf(tc.leading + hostTrailer)
			removed, err := setCodexBlock(doc, "")
			if err != nil || removed != foreign {
				t.Fatalf("disable: %v\n got %q\nwant %q", err, removed, foreign)
			}
			// An update rewrites the block after the leading content: later root keys from the
			// host then land before the block, outside it.
			updated, err := setCodexBlock(doc, approved)
			rest, ok := strings.CutPrefix(updated, crlf(tc.leading))
			if err != nil || !ok || !strings.HasPrefix(strings.TrimLeft(rest, "\r\n"), blockStart+tc.nl+serverHeader) {
				t.Fatalf("update: %v\n%q", err, updated)
			}
			if again, err := setCodexBlock(updated, ""); err != nil || again != foreign {
				t.Fatalf("disable after update: %v\n got %q\nwant %q", err, again, foreign)
			}
			edited := strings.Replace(doc, `Local\cross-ping`, `Local\other`, 1)
			if _, err := setCodexBlock(edited, ""); err == nil || !strings.Contains(err.Error(), "review before removal") {
				t.Fatalf("removed an edited cross-ping table: %v", err)
			}
		})
	}
}
