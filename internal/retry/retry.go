// Package retry spaces out repeated attempts at one piece of work, so that work which keeps
// failing does not hold up everything queued behind it.
package retry

import "time"

const (
	longest = 5 * time.Minute
	// patience is how long work may keep failing, while connected, before its owner should give
	// up, and enough how often it must really have been tried.
	patience = 30 * time.Minute
	enough   = 10
)

type attempt struct {
	next    time.Time
	last    time.Time     // up to when failing has been counted
	failing time.Duration // without disconnects and waiting
	tries   int
}

// Schedule remembers failed work by key. It lives in memory: after a restart every item may
// be tried at once again. The zero value is ready; it is not safe for concurrent use.
type Schedule struct{ items map[string]attempt }

// Due reports whether key may be tried now.
func (s *Schedule) Due(key string, now time.Time) bool { return !now.Before(s.items[key].next) }

// Failed records a failure and doubles the pause before the next try, from one second to five
// minutes. It reports true once key has kept failing for half an hour and at least ten tries.
// Do not call it for an attempt that was interrupted.
func (s *Schedule) Failed(key string, now time.Time) (giveUp bool) {
	a := s.items[key]
	if a.tries > 0 && now.After(a.last) {
		a.failing += now.Sub(a.last)
	}
	a.last = now
	pause := longest
	if a.tries < 9 {
		pause = min(longest, time.Second<<a.tries)
	}
	a.tries++
	s.set(key, a, now, pause)
	return a.tries >= enough && a.failing >= patience
}

// Wait postpones key for a fixed pause. It is for work that is not ready yet, not failing.
func (s *Schedule) Wait(key string, now time.Time, pause time.Duration) {
	a := s.items[key]
	a.last = now.Add(pause)
	s.set(key, a, now, pause)
}

// Resume starts a new connection: the time since each item last failed was spent offline and
// does not count.
func (s *Schedule) Resume(now time.Time) {
	for key, a := range s.items {
		if now.After(a.last) {
			a.last = now
			s.items[key] = a
		}
	}
}

func (s *Schedule) set(key string, a attempt, now time.Time, pause time.Duration) {
	if s.items == nil {
		s.items = map[string]attempt{}
	}
	for k, old := range s.items {
		if now.Sub(old.next) > time.Hour { // its owner settled it without telling us
			delete(s.items, k)
		}
	}
	a.next = now.Add(pause)
	s.items[key] = a
}

// Done forgets key.
func (s *Schedule) Done(key string) { delete(s.items, key) }
