package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Reservation request limits.
const (
	maxPatternLength = 300
)

// canonicalPath walks an absolute path component by component: "." and empty components are
// skipped, ".." removes the last component of the result so far, and every other component is
// appended and, when the result exists, replaced by its real path. Symbolic links are therefore
// resolved before "..", and components that do not exist (new files, globs) stay literal.
func canonicalPath(path string) string {
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	path = filepath.ToSlash(path)
	// A drive or UNC share is the starting directory, never a child of "/".
	volume := filepath.ToSlash(filepath.VolumeName(path))
	path = path[len(volume):]
	if len(volume) == 2 && volume[1] == ':' {
		volume = strings.ToUpper(volume) // match EvalSymlinks for existing drive paths
	}
	current := volume + "/"
	for _, component := range strings.Split(path, "/") {
		switch component {
		case "", ".":
			continue
		case "..":
			current = filepath.ToSlash(filepath.Dir(filepath.FromSlash(current)))
			continue
		}
		next := joinSlash(current, component)
		if real, err := filepath.EvalSymlinks(filepath.FromSlash(next)); err == nil {
			next = filepath.ToSlash(real)
		}
		current = next
	}
	return current
}

func joinSlash(dir, name string) string {
	if strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return dir + "/" + name
}

// RepoRoot returns the canonical repository root of dir: the top level reported by git, the working
// tree found without git when no usable git can be started, or dir itself outside a repository and
// when git refuses.
func RepoRoot(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("Can't determine the repository directory of the current session.")
	}
	top, ran := gitTopLevel(dir)
	if !ran {
		top = nativeTopLevel(dir)
	}
	if top == "" {
		top = dir
	}
	return canonicalPath(top), nil
}

// NormalizePattern turns raw, absolute or relative to cwd, into a pattern relative to root with "/"
// separators; ok is false when raw is empty, too long or outside the root.
func NormalizePattern(root, cwd, raw string) (pattern string, ok bool) {
	text := strings.TrimSpace(raw)
	if text == "" || utf8.RuneCountInString(text) > maxPatternLength {
		return "", false
	}
	text = filepath.ToSlash(text)
	var absolute string
	if filepath.IsAbs(filepath.FromSlash(text)) || strings.HasPrefix(text, "/") {
		absolute = canonicalPath(text)
	} else {
		absolute = canonicalPath(joinSlash(canonicalPath(cwd), text))
	}
	resolvedRoot := canonicalPath(root)
	if absolute == resolvedRoot {
		return "**", true
	}
	prefix := joinSlash(resolvedRoot, "")
	if !strings.HasPrefix(absolute, prefix) {
		return "", false
	}
	relative := strings.TrimPrefix(absolute, prefix)
	if strings.HasPrefix(relative, "..") || relative == "" {
		return "", false
	}
	return relative, true
}

func hasGlob(pattern string) bool {
	return strings.ContainsAny(pattern, "*?")
}

// PatternMatches reports whether path matches pattern.
func PatternMatches(pattern, path string) bool {
	return patternExpression(pattern).MatchString(path)
}

func patternExpression(pattern string) *regexp.Regexp {
	var source strings.Builder
	source.WriteString(`(?s)\A`)
	if !hasGlob(pattern) {
		source.WriteString(regexp.QuoteMeta(pattern))
		source.WriteString(`(?:/.*)?\z`)
		return regexp.MustCompile(source.String())
	}
	runes := []rune(pattern)
	for index := 0; index < len(runes); index++ {
		switch {
		case runes[index] == '*' && index+1 < len(runes) && runes[index+1] == '*':
			if index+2 < len(runes) && runes[index+2] == '/' {
				source.WriteString(`(?:.*/)?`) // "**/" also matches zero directories
				index += 2
			} else {
				source.WriteString(`.*`)
				index++
			}
		case runes[index] == '*':
			source.WriteString(`[^/]*`)
		case runes[index] == '?':
			source.WriteString(`[^/]`)
		default:
			source.WriteString(regexp.QuoteMeta(string(runes[index])))
		}
	}
	source.WriteString(`\z`)
	return regexp.MustCompile(source.String())
}

// Steps of a compiled pattern for the overlap check, mirroring patternExpression. Star and Any
// repeat or are skipped; Optional consumes nothing and either continues or skips `skip` steps.
type stepKind uint8

const (
	stepLiteral stepKind = iota
	stepOne              // ?
	stepStar             // *
	stepAny              // **
	stepOptional
)

type step struct {
	kind      stepKind
	character rune
	skip      int
}

func isExistingFile(root, pattern string) bool {
	if root == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(filepath.FromSlash(root), filepath.FromSlash(pattern)))
	return err == nil && !info.IsDir()
}

func globSteps(root, pattern string) []step {
	var steps []step
	runes := []rune(pattern)
	optionalDescendants := func() {
		steps = append(steps, step{kind: stepOptional, skip: 3}, step{kind: stepLiteral, character: '/'}, step{kind: stepAny})
	}
	if !hasGlob(pattern) {
		for _, character := range runes {
			steps = append(steps, step{kind: stepLiteral, character: character})
		}
		// A pattern without wildcards also covers everything below it, unless it is a known file.
		if !isExistingFile(root, pattern) {
			optionalDescendants()
		}
		return steps
	}
	for index := 0; index < len(runes); index++ {
		switch {
		case runes[index] == '*' && index+1 < len(runes) && runes[index+1] == '*':
			if index+2 < len(runes) && runes[index+2] == '/' {
				steps = append(steps, step{kind: stepOptional, skip: 3}, step{kind: stepAny}, step{kind: stepLiteral, character: '/'})
				index += 2
			} else {
				steps = append(steps, step{kind: stepAny})
				index++
			}
		case runes[index] == '*':
			steps = append(steps, step{kind: stepStar})
		case runes[index] == '?':
			steps = append(steps, step{kind: stepOne})
		default:
			steps = append(steps, step{kind: stepLiteral, character: runes[index]})
		}
	}
	return steps
}

func acceptSameCharacter(a, b step) bool {
	switch {
	case a.kind == stepLiteral && b.kind == stepLiteral:
		return a.character == b.character
	case a.kind == stepLiteral:
		return b.kind == stepAny || a.character != '/'
	case b.kind == stepLiteral:
		return a.kind == stepAny || b.character != '/'
	}
	return true
}

func repeats(s step) bool { return s.kind == stepStar || s.kind == stepAny }

// PatternsOverlap reports whether some path matches both patterns; root "" means no file system
// access. Both step sequences are walked together; a visited table bounds the search.
func PatternsOverlap(root, a, b string) bool {
	left, right := globSteps(root, a), globSteps(root, b)
	width := len(right) + 1
	visited := make([]bool, (len(left)+1)*width)
	var intersect func(i, j int) bool
	intersect = func(i, j int) bool {
		if visited[i*width+j] {
			return false
		}
		visited[i*width+j] = true
		if i == len(left) && j == len(right) {
			return true
		}
		if i < len(left) {
			s := left[i]
			if s.kind == stepOptional && intersect(i+s.skip, j) {
				return true
			}
			if (s.kind == stepOptional || repeats(s)) && intersect(i+1, j) {
				return true
			}
		}
		if j < len(right) {
			s := right[j]
			if s.kind == stepOptional && intersect(i, j+s.skip) {
				return true
			}
			if (s.kind == stepOptional || repeats(s)) && intersect(i, j+1) {
				return true
			}
		}
		if i == len(left) || j == len(right) {
			return false
		}
		x, y := left[i], right[j]
		if x.kind == stepOptional || y.kind == stepOptional || !acceptSameCharacter(x, y) {
			return false
		}
		nextI, nextJ := i+1, j+1
		if repeats(x) {
			nextI = i
		}
		if repeats(y) {
			nextJ = j
		}
		return intersect(nextI, nextJ)
	}
	return intersect(0, 0)
}

var patchHeaders = []*regexp.Regexp{
	regexp.MustCompile(`\*\*\* (?:Update|Add|Delete) File: ([^\n"]+)`),
	regexp.MustCompile(`\*\*\* Move to: ([^\n"]+)`),
}

// EditedFiles extracts the edited files from a tool input: the file_path and notebook_path fields
// when present, otherwise the file headers of a patch anywhere in the input.
func EditedFiles(toolInput any) []string {
	var files []string
	seen := map[string]bool{}
	add := func(file string) {
		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}
	if object, ok := toolInput.(map[string]any); ok {
		for _, key := range []string{"file_path", "notebook_path"} {
			if value, ok := object[key].(string); ok {
				add(value)
			}
		}
	}
	if len(files) > 0 {
		return files
	}
	text, ok := toolInput.(string)
	if !ok {
		data, err := json.Marshal(toolInput)
		if err != nil {
			return nil
		}
		text = string(data)
	}
	text = strings.ReplaceAll(text, `\n`, "\n")
	for _, header := range patchHeaders {
		for _, match := range header.FindAllStringSubmatch(text, -1) {
			if file := strings.TrimSpace(match[1]); file != "" {
				add(file)
			}
		}
	}
	return files
}

// Describe renders one reservation for agents.
func Describe(r Reservation, holder store.Session, now int64) string {
	minutes := math.Max(1, math.Floor(float64(r.ExpiresAt-now)/60000+0.5))
	text := fmt.Sprintf("%s  ·  %s [%s]  ·  %d min left", r.Pattern, holder.Name, holder.Ref, int64(minutes))
	if reason := strings.TrimSpace(r.Reason); reason != "" {
		text += "  ·  " + reason
	}
	return text
}
