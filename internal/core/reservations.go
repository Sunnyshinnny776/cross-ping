package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/store"
)

// Reservation is a reservation record, stored by the store.
type Reservation = store.Reservation

// Conflict is an overlap with, or an edit-guard hit on, another session's reservation.
type Conflict struct {
	Pattern string // the caller's pattern, or for GuardHits the edited file relative to the root
	Other   Reservation
	Holder  store.Session
}

// ReserveResult is the outcome of Reserve.
type ReserveResult struct {
	Root       string
	Patterns   []string
	TTLMinutes float64
	Conflicts  []Conflict
}

// Reservation limits.
const (
	maxReservePaths = 50
	defaultTTL      = 30
	minTTL, maxTTL  = 1, 480
	maxReasonLength = 200
)

var (
	errReserveCount = errors.New("Reserve between 1 and 50 paths at a time.")
	errTTL          = errors.New("ttl_minutes must be between 1 and 480.")
	errNoRepository = errors.New("Can't determine the repository directory of the current session.")
	errReleasePaths = errors.New("paths must be an array of strings.")
)

// Reserve stores the session's reservations in the repository root of its cwd and reports every
// overlap with an active reservation of another session there. paths, reason and ttl are the raw
// tool arguments. A failed check changes nothing.
func Reserve(s store.Session, paths, reason, ttl any) (ReserveResult, error) {
	list := pathList(paths)
	if len(list) < 1 || len(list) > maxReservePaths {
		return ReserveResult{}, errReserveCount
	}
	minutes, err := parseTTL(ttl)
	if err != nil {
		return ReserveResult{}, err
	}
	if s.Cwd == "" {
		return ReserveResult{}, errNoRepository
	}
	root, err := RepoRoot(s.Cwd)
	if err != nil {
		return ReserveResult{}, err
	}
	var patterns []string
	for _, raw := range list {
		text, present := rawText(raw)
		pattern, ok := NormalizePattern(root, s.Cwd, text)
		if !present || !ok {
			return ReserveResult{}, fmt.Errorf("Path %s is invalid or not inside the current repository %s.", text, root)
		}
		if !slices.Contains(patterns, pattern) {
			patterns = append(patterns, pattern)
		}
	}
	note := reasonText(reason)

	h := newHolders(store.HasReservations()) // read before the lock
	result := ReserveResult{Root: root, Patterns: patterns, TTLMinutes: minutes}
	err = store.WithLock(store.ReservationsLock, func() error {
		at := now()
		own := map[string]Reservation{}
		active := h.activeLocked(at)
		for _, pattern := range patterns {
			for _, other := range active {
				if other.Session != s.Session && other.Root == root && PatternsOverlap(root, pattern, other.Pattern) {
					holder, _ := h.get(other.Session)
					result.Conflicts = append(result.Conflicts, Conflict{Pattern: pattern, Other: other, Holder: holder})
				}
			}
		}
		for _, r := range active {
			if r.Session == s.Session {
				own[r.ID] = r
			}
		}
		var written []string // IDs written by this request, in order
		for _, pattern := range patterns {
			id := store.ReservationID(s.Session, root, pattern)
			r, renewing := own[id]
			if !renewing {
				// Renewal keeps createdAt and acknowledgedBy, so others are not paused again.
				r = Reservation{ID: id, Session: s.Session, Root: root, Pattern: pattern, CreatedAt: at, AcknowledgedBy: []string{}}
			}
			r.Reason, r.ExpiresAt = note, at+int64(math.Round(minutes*60000))
			if err := store.WriteReservation(r); err != nil {
				return undoReserve(written, own, fmt.Errorf("Couldn't reserve %s: %w", pattern, err))
			}
			written = append(written, id)
		}
		return nil
	})
	if err != nil {
		return ReserveResult{}, err
	}
	return result, nil
}

// undoReserve restores, in the same lock hold, what a failed request had already written: a renewed
// reservation gets its previous record back and a new one is deleted, so a failed request changes
// nothing. If that fails too, the error names the patterns still in effect.
func undoReserve(written []string, previous map[string]Reservation, cause error) error {
	var left []string
	var errs []error
	for _, id := range written {
		var err error
		if r, renewed := previous[id]; renewed {
			err = store.WriteReservation(r)
		} else {
			err = store.DeleteReservation(id)
		}
		if err != nil {
			errs = append(errs, err)
			if r, ok := store.ReadReservation(id); ok {
				left = append(left, r.Pattern)
			}
		}
	}
	if len(errs) == 0 {
		return cause
	}
	return fmt.Errorf("%w. Undoing it failed too, so these reservations may still be in effect: %s: %w",
		cause, strings.Join(left, ", "), errors.Join(errs...))
}

// Release removes the session's reservations in the repository root of its cwd: all of them when
// paths is nil, otherwise those whose pattern equals a normalized element of paths, which must be
// an array of strings. An MCP caller passes nil only for an absent argument; an explicit JSON null
// is passed as any other non-array value (json.RawMessage("null")) and fails.
func Release(s store.Session, paths any) (root string, released []string, err error) {
	var items []string
	if paths != nil {
		var ok bool
		if items, ok = stringArray(paths); !ok {
			return "", nil, errReleasePaths
		}
	}
	if s.Cwd == "" {
		return "", nil, errNoRepository
	}
	if root, err = RepoRoot(s.Cwd); err != nil {
		return "", nil, err
	}
	var wanted map[string]bool
	if paths != nil {
		wanted = map[string]bool{}
		for _, item := range items {
			if pattern, ok := NormalizePattern(root, s.Cwd, item); ok {
				wanted[pattern] = true
			}
		}
	}
	if !store.HasReservations() || (wanted != nil && len(wanted) == 0) {
		return root, nil, nil
	}
	err = store.WithLock(store.ReservationsLock, func() error {
		for _, r := range store.ListReservations() {
			if r.Session != s.Session || r.Root != root || (wanted != nil && !wanted[r.Pattern]) {
				continue
			}
			if err := store.DeleteReservation(r.ID); err != nil {
				return err
			}
			released = append(released, r.Pattern)
		}
		return nil
	})
	return root, released, err
}

// ReleaseAll removes all reservations of a session in every root; session end does this through
// store.EndSession.
func ReleaseAll(sessionID string) error { return store.ReleaseReservations(sessionID) }

// Active returns the active reservations of root, or of all roots when root is "", sorted by
// createdAt. Inactive ones it finds are deleted when the lock is free.
func Active(root string) ([]Reservation, error) {
	if !store.HasReservations() {
		return nil, nil
	}
	h := newHolders(true)
	at := now()
	var active []Reservation
	var stale []string
	for _, r := range store.ListReservations() {
		switch {
		case !h.active(r, at):
			stale = append(stale, r.ID)
		case root == "" || r.Root == root:
			active = append(active, r)
		}
	}
	if len(stale) > 0 {
		if lock, ok, err := store.TryLock(store.ReservationsLock); err == nil && ok {
			for _, id := range stale {
				// Re-read under the lock: the record may have been renewed meanwhile.
				if r, ok := store.ReadReservation(id); ok && !h.active(r, now()) {
					store.DeleteReservation(id)
				}
			}
			lock.Release()
		}
	}
	return active, nil
}

// GuardHits returns each (file, reservation) pair where a file about to be edited matches an active
// reservation of another session in the repository root of cwd and the reservation has not yet
// paused this session; it records the acknowledgement in the same lock hold, so a retry passes.
// Nothing is looked up while cross-ping or editGuard is off, and git does not run when no
// reservation exists. Files that cannot be normalized are skipped.
func GuardHits(sessionID, cwd string, files []string) ([]Conflict, error) {
	if len(files) == 0 || cwd == "" || !store.HasReservations() || !store.Enabled() || !store.CurrentOptions().EditGuard {
		return nil, nil
	}
	root, err := RepoRoot(cwd)
	if err != nil {
		return nil, nil
	}
	var edited []string
	for _, file := range files {
		if path, ok := NormalizePattern(root, cwd, file); ok && path != "**" && !slices.Contains(edited, path) {
			edited = append(edited, path)
		}
	}
	h := newHolders(true)
	at := now()
	matches := func(r Reservation, path string) bool {
		return r.Session != sessionID && r.Root == root && PatternMatches(r.Pattern, path)
	}
	// Lock-free pass: most edits hit nothing, or only reservations that already paused this session.
	pending := false
	for _, r := range store.ListReservations() {
		for _, path := range edited {
			if matches(r, path) && !slices.Contains(r.AcknowledgedBy, sessionID) && h.active(r, at) {
				pending = true
			}
		}
	}
	if !pending {
		return nil, nil
	}
	var hits []Conflict
	err = store.WithLock(store.ReservationsLock, func() error {
		active := h.activeLocked(now())
		acknowledged := map[string]bool{} // reservations this call acknowledged
		for _, path := range edited {
			for index := range active {
				r := active[index]
				if !matches(r, path) || (slices.Contains(r.AcknowledgedBy, sessionID) && !acknowledged[r.ID]) {
					continue
				}
				if !acknowledged[r.ID] {
					r.AcknowledgedBy = append(slices.Clone(r.AcknowledgedBy), sessionID)
					if err := store.WriteReservation(r); err != nil {
						return err
					}
					active[index], acknowledged[r.ID] = r, true
				}
				holder, _ := h.get(r.Session)
				hits = append(hits, Conflict{Pattern: path, Other: r, Holder: holder})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hits, nil
}

// holders tells which reservation holders are online during one operation: the online sessions read
// before the lock, and a direct check of a holder missing from them. Not for concurrent use.
type holders struct {
	online  map[string]store.Session
	checked map[string]bool
}

func newHolders(snapshot bool) *holders {
	h := &holders{online: map[string]store.Session{}, checked: map[string]bool{}}
	if snapshot {
		sessions, _ := store.Online()
		for _, s := range sessions {
			h.online[s.Session] = s
		}
	}
	return h
}

func (h *holders) get(id string) (store.Session, bool) {
	if s, ok := h.online[id]; ok {
		return s, true
	}
	if !h.checked[id] {
		h.checked[id] = true
		if s, ok := store.Read(id); ok && store.Live(s) {
			h.online[id] = s
			return s, true
		}
	}
	return store.Session{}, false
}

func (h *holders) active(r Reservation, at int64) bool {
	if r.ExpiresAt <= at {
		return false
	}
	_, ok := h.get(r.Session)
	return ok
}

// activeLocked returns the active reservations and deletes the inactive ones; the caller holds the
// reservations lock, so the records it reads are current.
func (h *holders) activeLocked(at int64) []Reservation {
	var active []Reservation
	for _, r := range store.ListReservations() {
		if h.active(r, at) {
			active = append(active, r)
		} else {
			store.DeleteReservation(r.ID)
		}
	}
	return active
}

// pathList treats an array as the paths and any other value as one path.
func pathList(paths any) []any {
	switch v := paths.(type) {
	case []any:
		return v
	case []string:
		list := make([]any, len(v))
		for index, item := range v {
			list[index] = item
		}
		return list
	}
	return []any{paths}
}

// rawText converts one path argument to text; present is false for a missing value, which is
// reported as "undefined".
func rawText(v any) (text string, present bool) {
	switch v := v.(type) {
	case nil:
		return "undefined", false
	case string:
		return v, true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case json.Number:
		return v.String(), true
	}
	return fmt.Sprint(v), true
}

var decimalNumber = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// parseTTL converts ttl_minutes like JavaScript Number() for numbers and decimal strings; a missing
// value is 30.
func parseTTL(v any) (float64, error) {
	var minutes float64
	switch v := v.(type) {
	case nil:
		return defaultTTL, nil
	case float64:
		minutes = v
	case int:
		minutes = float64(v)
	case json.Number:
		parsed, err := strconv.ParseFloat(v.String(), 64)
		if err != nil {
			return 0, errTTL
		}
		minutes = parsed
	case string:
		text := strings.TrimSpace(v)
		if text != "" {
			if !decimalNumber.MatchString(text) {
				return 0, errTTL
			}
			parsed, err := strconv.ParseFloat(text, 64)
			if err != nil {
				return 0, errTTL
			}
			minutes = parsed
		}
	default:
		return 0, errTTL
	}
	if math.IsNaN(minutes) || math.IsInf(minutes, 0) || minutes < minTTL || minutes > maxTTL {
		return 0, errTTL
	}
	return minutes, nil
}

// reasonText converts reason to a string, trimmed and cut to 200 characters.
func reasonText(v any) string {
	var text string
	switch v := v.(type) {
	case nil:
	case string:
		text = v
	default:
		text = fmt.Sprint(v)
	}
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > maxReasonLength {
		text = string([]rune(text)[:maxReasonLength])
	}
	return text
}

// stringArray accepts only an array whose elements are all strings.
func stringArray(v any) ([]string, bool) {
	switch v := v.(type) {
	case []string:
		return v, true
	case []any:
		items := make([]string, len(v))
		for index, item := range v {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			items[index] = text
		}
		return items, true
	}
	return nil, false
}
