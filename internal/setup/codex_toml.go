package setup

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

const (
	blockStart   = "# >>> cross-ping >>>"
	blockEnd     = "# <<< cross-ping <<<"
	serverHeader = "[mcp_servers.cross-ping]"
)

// scanTOML visits complete top-level statements, with byte offsets including
// their line ending. Quoted/key-like text in arrays and strings is never
// considered a standalone table header or ownership marker.
func scanTOML(s string, visit func(start, end int, stmt string) error) error {
	var quote byte
	var triple bool
	var brackets []byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
				continue
			}
			if c == '\n' && !triple {
				return errors.New("newline in a single-line TOML string")
			}
			if c != quote {
				continue
			}
			if triple {
				run := 1
				for i+run < len(s) && s[i+run] == quote {
					run++
				}
				i += run - 1
				if run < 3 {
					continue
				}
				if run > 5 {
					return errors.New("invalid TOML quote sequence")
				}
			}
			quote = 0
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			triple = i+2 < len(s) && s[i+1] == c && s[i+2] == c
			if triple {
				i += 2
			}
		case '#':
			n := strings.IndexByte(s[i:], '\n')
			if n < 0 {
				i = len(s) - 1
			} else {
				i += n - 1
			}
		case '[', '{':
			brackets = append(brackets, c)
		case ']', '}':
			if len(brackets) == 0 || (brackets[len(brackets)-1] == '[') != (c == ']') {
				return errors.New("unbalanced TOML delimiters")
			}
			brackets = brackets[:len(brackets)-1]
		case '\n':
			if len(brackets) == 0 {
				if err := visit(start, i+1, strings.TrimSpace(s[start:i])); err != nil {
					return err
				}
				start = i + 1
			}
		}
	}
	if quote != 0 || len(brackets) != 0 {
		return errors.New("unterminated TOML value")
	}
	if start < len(s) {
		return visit(start, len(s), strings.TrimSpace(s[start:]))
	}
	return nil
}

// keyPath reads only the TOML keys preceding a table close or assignment.
// Decoding quoted components keeps e.g. "mcp_servers.other" one key.
func keyPath(s string) ([]string, string, error) {
	var keys []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, "", errors.New("missing TOML key")
		}
		var key string
		var n int
		if q := s[0]; q == '"' || q == '\'' {
			for n = 1; n < len(s) && s[n] != q; n++ {
				if q == '"' && s[n] == '\\' {
					n++
				}
			}
			if n >= len(s) {
				return nil, "", errors.New("unclosed TOML key")
			}
			key = s[1:n]
			n++
			if q == '"' {
				var err error
				key, err = strconv.Unquote(s[:n])
				if err != nil {
					return nil, "", err
				}
			}
		} else {
			for n < len(s) {
				c := s[n]
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
					break
				}
				n++
			}
			if n == 0 {
				return nil, "", errors.New("invalid TOML key")
			}
			key = s[:n]
		}
		keys = append(keys, key)
		s = strings.TrimLeft(s[n:], " \t")
		if !strings.HasPrefix(s, ".") {
			return keys, s, nil
		}
		s = s[1:]
	}
}

func isServer(keys []string) bool {
	return len(keys) >= 2 && keys[0] == "mcp_servers" && keys[1] == "cross-ping"
}

// checkCodexDeclarations checks namespace conflicts in the surrounding TOML.
// Assigning the parent directly (even an inline table with only other servers)
// seals it: TOML forbids adding the cross-ping subtable afterwards.
func checkCodexDeclarations(doc string, generated bool) error {
	_, err := inspectCodexDeclarations(doc, generated)
	return err
}

func inspectCodexDeclarations(doc string, generated bool) (bool, error) {
	manualGrant := false
	isManualGrant := func(path []string) bool {
		return !generated && isServer(path) && len(path) >= 4 && path[2] == "tools" && path[3] == "share_files"
	}
	var table []string
	err := scanTOML(doc, func(_, _ int, line string) error {
		switch {
		case line == blockStart || line == blockEnd:
			return errors.New("unexpected cross-ping block marker")
		case line == "" || line[0] == '#':
			return nil
		case line[0] == '[':
			arrayTable := strings.HasPrefix(line, "[[")
			line = strings.TrimPrefix(line, "[")
			if arrayTable {
				line = line[1:]
			}
			keys, rest, err := keyPath(line)
			if err != nil || !strings.HasPrefix(rest, "]") {
				return errors.New("invalid TOML table header")
			}
			table = keys
			if isManualGrant(table) && !arrayTable {
				manualGrant = true
				return nil
			}
			if generated && (!isServer(table) || arrayTable) {
				return errors.New("unexpected table in cross-ping declaration")
			}
			if !generated && (isServer(table) || arrayTable && len(table) == 1 && table[0] == "mcp_servers") {
				return errors.New("cross-ping MCP table conflicts with existing configuration")
			}
		default:
			keys, rest, err := keyPath(line)
			if err != nil || !strings.HasPrefix(rest, "=") {
				return errors.New("invalid TOML assignment")
			}
			path := append(table[:len(table):len(table)], keys...)
			if isManualGrant(path) {
				manualGrant = true
				return nil
			}
			if !generated && (isServer(path) || len(path) == 1 && path[0] == "mcp_servers") {
				return errors.New("cross-ping MCP table conflicts with an existing assignment")
			}
		}
		return nil
	})
	return manualGrant, err
}

// The footer records precisely the newlines we inserted and authenticates
// nothing: the checksum only detects manual edits before replacement/removal.
func blockFooter(prefix, body string) string {
	return fmt.Sprintf("# cross-ping separator=%d sha256=%x", len(prefix), sha256.Sum256([]byte(prefix+body)))
}

type blockSpan struct {
	start, end              int
	leading, body, retained string
}

// Codex may write its own configuration inside the markers: root keys before
// the cross-ping server table (TOML requires them before every table, so they
// land after the start marker when the block opens the file) and tables
// appended before the trailing marker comments. The declaration always starts
// at the server table, so everything before it is leading foreign content; the
// owned part ends before the first independent table. The original footer must
// still verify the complete owned declaration, including every value and
// separator.
func splitCodexBody(body string) (leading, owned, retained string) {
	first, last, boundary := -1, 0, -1
	err := scanTOML(body, func(start, end int, line string) error {
		if boundary >= 0 || line == "" || strings.HasPrefix(line, "#") {
			return nil
		}
		server := false
		if strings.HasPrefix(line, "[") {
			keys, _, err := keyPath(strings.TrimLeft(line, "["))
			if err != nil {
				return err
			}
			server = isServer(keys)
		}
		switch {
		case first < 0 && !server:
			return nil
		case first < 0:
			first = start
		case strings.HasPrefix(line, "[") && !server:
			boundary = last
			return nil
		}
		last = end
		return nil
	})
	if err != nil || first < 0 {
		return "", body, ""
	}
	if boundary < 0 {
		return body[:first], body[first:], ""
	}
	return body[:first], body[first:boundary], body[boundary:]
}

func matchesBlockFooter(prefix, body, footer, nl string) bool {
	if blockFooter(prefix, body) == footer {
		return true
	}
	// Codex on Windows can reserialize a CRLF file as LF. Check the original
	// checksum in that spelling too, without rewriting the surrounding text.
	if nl == "\n" && !strings.ContainsAny(prefix+body, "\r") {
		return blockFooter(strings.ReplaceAll(prefix, "\n", "\r\n"), strings.ReplaceAll(body, "\n", "\r\n")) == footer
	}
	return false
}

func findCodexBlock(doc string) (*blockSpan, error) {
	var span *blockSpan
	bodyStart := -1
	err := scanTOML(doc, func(start, end int, line string) error {
		switch line {
		case blockStart:
			if span != nil {
				return errors.New("duplicate cross-ping start marker")
			}
			span = &blockSpan{start: start}
			bodyStart = end
		case blockEnd:
			if bodyStart < 0 {
				return errors.New("unmatched cross-ping end marker")
			}
			content := doc[bodyStart:start]
			data := strings.TrimSuffix(strings.TrimSuffix(content, "\n"), "\r")
			footerAt := strings.LastIndexByte(data, '\n') + 1
			body, footer := data[:footerAt], data[footerAt:]
			nl := "\n"
			if strings.HasSuffix(body, "\r\n") {
				nl = "\r\n"
			}
			if doc[span.start:bodyStart] != blockStart+nl || doc[start:end] != blockEnd+nl ||
				content != body+footer+nl {
				return errors.New("modified cross-ping block markers")
			}
			leading, owned, retained := splitCodexBody(body)
			// One blank-line separator needs at most two CRLFs.
			for n := 0; n <= 4 && n <= span.start; n++ {
				prefix := doc[span.start-n : span.start]
				if strings.Trim(prefix, "\r\n") == "" && matchesBlockFooter(prefix, owned, footer, nl) {
					span.start -= n
					span.end = end
					span.leading, span.body, span.retained = leading, owned, retained
					bodyStart = -1
					return nil
				}
			}
			return errors.New("modified cross-ping block: review before removal")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if bodyStart >= 0 {
		return nil, errors.New("unmatched cross-ping start marker")
	}
	return span, nil
}

func inspectCodexConfig(doc string) (*blockSpan, bool, error) {
	span, err := findCodexBlock(doc)
	if err != nil {
		return nil, false, err
	}
	outside := doc
	if span != nil {
		outside = doc[:span.start] + span.leading + "\n" + span.retained + doc[span.end:]
	}
	manual, err := inspectCodexDeclarations(outside, false)
	return span, manual, err
}

// Only consider complete, canonical tool tables. Removing the added suffix
// must reveal a previously valid block, including its original checksum.
// Scan statements rather than matching text inside comments or strings.
func codexApprovalRepair(doc string) (string, []string) {
	const header = "[mcp_servers.cross-ping.tools."
	type approval struct {
		start, value, end int
		inside            bool
	}
	var tables []approval
	var names []string
	inside, inTable := false, false
	err := scanTOML(doc, func(start, end int, line string) error {
		switch {
		case line == blockStart:
			inside = true
		case line == blockEnd:
			inside = false
		case strings.HasPrefix(line, "["):
			inTable = strings.HasPrefix(line, header)
			if !inTable {
				return nil
			}
			name := strings.TrimSuffix(strings.TrimPrefix(line, header), "]")
			if !inside && name == "share_files" {
				// The surrounding declaration stays user-owned.
				inTable = false
				return nil
			}
			if !store.IsApprovalTool(name) || slices.Contains(names, name) || line != header+name+"]" {
				return errors.New("unexpected approval table")
			}
			names = append(names, name)
			tables = append(tables, approval{start: start, value: end, inside: inside})
		case inTable && line != "" && !strings.HasPrefix(line, "#"):
			table := &tables[len(tables)-1]
			if table.value != start || line != `approval_mode = "approve"` {
				return errors.New("unexpected approval setting")
			}
			table.end = end
		}
		return nil
	})
	if err != nil || len(names) == 0 {
		return "", nil
	}
	tools, err := store.ParseToolList(strings.Join(names, ","), "--codex-approve")
	if err != nil {
		return "", nil
	}
	for _, table := range slices.Backward(tables) {
		if table.end == 0 {
			return "", nil
		}
		start := table.start
		if table.inside {
			// A generated approval starts after a single blank line.
			if strings.HasSuffix(doc[:start], "\r\n\r\n") {
				start -= 2
			} else if strings.HasSuffix(doc[:start], "\n\n") {
				start--
			} else {
				return "", nil
			}
		}
		doc = doc[:start] + doc[table.end:]
		if span, _, err := inspectCodexConfig(doc); err == nil && span != nil {
			return doc, tools
		}
	}
	return "", nil
}

// setCodexBlock replaces an installed block in place or appends a new block.
// An empty declaration removes it. On error there is no output to write.
func setCodexBlock(doc, declaration string) (string, error) {
	span, err := findCodexBlock(doc)
	if err != nil {
		return "", err
	}
	before, after := doc, ""
	if span != nil {
		before, after = doc[:span.start]+span.leading, span.retained+doc[span.end:]
		if span.retained != "" && before != "" && !strings.HasSuffix(before, "\n") && !strings.HasPrefix(after, "\n") && !strings.HasPrefix(after, "\r\n") {
			after = "\n" + after
		}
	}
	if span == nil && declaration == "" {
		return doc, nil
	}
	if err := checkCodexDeclarations(before+"\n"+after, false); err != nil {
		return "", err
	}
	if declaration == "" {
		return before + after, nil
	}
	declaration = strings.TrimRight(strings.ReplaceAll(declaration, "\r\n", "\n"), "\n")
	first, _, _ := strings.Cut(declaration, "\n")
	if first != serverHeader {
		return "", errors.New("expected cross-ping server table first")
	}
	if err := checkCodexDeclarations(declaration, true); err != nil {
		return "", err
	}
	nl := "\n"
	if i := strings.IndexByte(doc, '\n'); i > 0 && doc[i-1] == '\r' {
		nl = "\r\n"
	}
	prefix := ""
	if before != "" && !strings.HasSuffix(before, nl+nl) {
		prefix = nl
		if !strings.HasSuffix(before, nl) {
			prefix += nl
		}
	}
	body := strings.ReplaceAll(declaration, "\n", nl) + nl
	return before + prefix + blockStart + nl + body + blockFooter(prefix, body) + nl + blockEnd + nl + after, nil
}
