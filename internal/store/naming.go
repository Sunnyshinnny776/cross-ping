package store

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// SessionRef returns the first 6 hex digits of SHA-1 of the session ID.
func SessionRef(id string) string { return sha1Hex(id)[:6] }

func sha1Hex(text string) string {
	sum := sha1.Sum([]byte(text))
	return hex.EncodeToString(sum[:])
}

var customName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// NormalizeName trims and lowercases a custom name; ok is false unless it matches
// ^[a-z0-9][a-z0-9._-]{0,39}$.
func NormalizeName(value string) (name string, ok bool) {
	name = strings.ToLower(strings.TrimSpace(value))
	return name, customName.MatchString(name)
}

var slugSeparators = regexp.MustCompile(`[^a-z0-9]+`)

// slug lowercases text, turns each run of other characters into one "-", trims "-" and cuts the
// result to limit characters.
func slug(text string, limit int) string {
	result := strings.Trim(slugSeparators.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if limit < 0 {
		limit = 0
	}
	if len(result) > limit {
		result = strings.TrimRight(result[:limit], "-")
	}
	return result
}

// themes are the four fixed word groups of default names, in their fixed order, each at most 7
// letters: communication, the night sky, weather and climate, materials and gems.
var themes = [4][20]string{
	{"echo", "bravo", "delta", "lima", "oscar", "romeo", "sierra", "tango", "victor", "hotel",
		"radio", "radar", "sonar", "morse", "beacon", "pulse", "relay", "signal", "wave", "dial"},
	{"nova", "comet", "orbit", "mars", "venus", "earth", "saturn", "jupiter", "neptune", "pluto",
		"sun", "moon", "star", "cosmos", "galaxy", "nebula", "orion", "vega", "sirius", "meteor"},
	{"breeze", "cloud", "rain", "snow", "frost", "mist", "hail", "storm", "dew", "gust",
		"thunder", "sunny", "sleet", "monsoon", "rainbow", "drought", "typhoon", "drizzle", "cyclone", "blaze"},
	{"ruby", "jade", "amber", "diamond", "pearl", "gold", "silver", "copper", "iron", "steel",
		"bronze", "quartz", "agate", "topaz", "garnet", "opalite", "flint", "silk", "linen", "glass"},
}

// themeKey is what fixes the theme of a directory: the Git common dir of the repository that
// contains cwd, shared by all of its worktrees, or cwd itself outside Git. It reads the .git entry,
// a worktree's gitdir file and its commondir file; it never runs git.
func themeKey(cwd string) string {
	if cwd == "" {
		return ""
	}
	dir := filepath.Clean(cwd)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for current := dir; ; {
		if common, ok := gitCommonDir(filepath.Join(current, ".git")); ok {
			if resolved, err := filepath.EvalSymlinks(common); err == nil {
				common = resolved
			}
			return common
		}
		parent := filepath.Dir(current)
		if parent == current {
			return dir
		}
		current = parent
	}
}

// gitCommonDir resolves a .git entry: a directory is the git dir; a file holds "gitdir: <path>". A
// git dir with a commondir file (a linked worktree) points at the shared one.
func gitCommonDir(entry string) (string, bool) {
	info, err := os.Stat(entry)
	if err != nil {
		return "", false
	}
	gitDir := entry
	if !info.IsDir() {
		data, err := os.ReadFile(entry)
		if err != nil {
			return "", false
		}
		target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if !ok || strings.TrimSpace(target) == "" {
			return "", false
		}
		gitDir = absoluteFrom(filepath.Dir(entry), strings.TrimSpace(target))
	}
	if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		if common := strings.TrimSpace(string(data)); common != "" {
			return absoluteFrom(gitDir, common), true
		}
	}
	return filepath.Clean(gitDir), true
}

func absoluteFrom(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// hashIndex is the first 8 hex digits of SHA-1 of text, modulo n.
func hashIndex(text string, n int) int {
	value, _ := strconv.ParseUint(sha1Hex(text)[:8], 16, 64)
	return int(value % uint64(n))
}

// nameTaken reports whether another online session uses name.
func nameTaken(name, id string, live []Session) *Session {
	for index := range live {
		if live[index].Session != id && live[index].Name == name {
			return &live[index]
		}
	}
	return nil
}

// defaultName allocates <account>.<project>.<word>: the repository of cwd fixes the theme, the
// session ID the word, and a name taken by another online session moves on within the theme.
func defaultName(account, provider, cwd, id string, live []Session) string {
	prefix := slug(account, 12)
	if prefix == "" {
		prefix = slug(provider, 12)
	}
	if prefix == "" {
		prefix = "agent"
	}
	project := ""
	if cwd != "" {
		project = slug(filepath.Base(filepath.Clean(cwd)), 40-len(prefix)-9-2)
	}
	if project == "" {
		project = "session"
	}
	base := prefix + "." + project
	words := themes[hashIndex(themeKey(cwd), len(themes))]
	start := hashIndex(id, len(words))
	for offset := 0; offset < len(words); offset++ {
		candidate := base + "." + words[(start+offset)%len(words)]
		if nameTaken(candidate, id, live) == nil {
			return candidate
		}
	}
	for index := 2; ; index++ {
		candidate := fmt.Sprintf("%s.%s%d", base, words[start], index)
		if nameTaken(candidate, id, live) == nil {
			return candidate
		}
	}
}

// noticeWord is the form of a notice name's base word.
var noticeWord = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,19}$`)

// noticeName allocates the short notice name of s once: its base (NoticeFallback), with -2, -3, …
// appended while another online session of the same provider shows the same name. It never changes
// afterwards, so renaming or other sessions leaving keep it until the session ends.
func noticeName(s Session, live []Session) string {
	base := NoticeFallback(s.Session, s.Name, s.NameSource, s.Cwd)
	candidate := base
	for index := 2; noticeTaken(candidate, s, live); index++ {
		candidate = fmt.Sprintf("%s-%d", base, index)
	}
	return candidate
}

func noticeTaken(candidate string, s Session, live []Session) bool {
	for _, other := range live {
		if other.Session != s.Session && other.Provider == s.Provider && other.Notice() == candidate {
			return true
		}
	}
	return false
}

func lastPart(name string) string { return name[strings.LastIndex(name, ".")+1:] }

// NoticeFallback is the base of a session's notice name, and the notice name of a record or party
// written before notice names existed: the last part of a generated name, otherwise the theme word
// that the session ID selects in the theme of cwd ("" when unknown). It never shows a long custom
// name or the ref.
func NoticeFallback(id, name, nameSource, cwd string) string {
	if part := lastPart(name); nameSource == NameGenerated && noticeWord.MatchString(part) {
		return part
	}
	return themes[hashIndex(themeKey(cwd), len(themes))][hashIndex(id, len(themes[0]))]
}

// generatedWord is the word of a name that has the generated form <account>.<project>.<word>: three
// dot-separated parts whose last is a theme word, optionally with a numeric suffix.
func generatedWord(name string) (string, bool) {
	parts := strings.Split(name, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	word := parts[2]
	stem := strings.TrimRight(word, "0123456789")
	for _, theme := range themes {
		for _, candidate := range theme {
			if stem == candidate {
				return word, true
			}
		}
	}
	return "", false
}

// RemoteNoticeFallback is the notice name of a remote party whose peer advertised none: the word of
// a name of the generated form, otherwise the theme word its identity selects. A remote party has
// no name source, so the last part of an arbitrary custom name is never taken.
func RemoteNoticeFallback(identity, name string) string {
	if word, ok := generatedWord(name); ok {
		return word
	}
	return themes[hashIndex("", len(themes))][hashIndex(identity, len(themes[0]))]
}

// Notice is the session's notice name, or the fallback for an earlier record.
func (s Session) Notice() string {
	if s.NoticeName != "" {
		return s.NoticeName
	}
	return NoticeFallback(s.Session, s.Name, s.NameSource, s.Cwd)
}

// customOrNumbered keeps a preferred name, or appends -2, -3, … within 40 characters when another
// online session uses it.
func customOrNumbered(name, id string, live []Session) string {
	if nameTaken(name, id, live) == nil {
		return name
	}
	for index := 2; ; index++ {
		suffix := fmt.Sprintf("-%d", index)
		base := name
		if len(base) > 40-len(suffix) {
			base = base[:40-len(suffix)]
		}
		if candidate := base + suffix; nameTaken(candidate, id, live) == nil {
			return candidate
		}
	}
}
