package retry

import (
	"testing"
	"time"
)

func TestScheduleBacksOffThenGivesUp(t *testing.T) {
	var s Schedule
	start := time.Now()
	now := start
	if !s.Due("a", now) {
		t.Fatal("new work must be due")
	}
	var pauses []time.Duration
	for !s.Failed("a", now) {
		if s.Due("a", now) || !s.Due("b", now) {
			t.Fatal("only the failed work waits")
		}
		next := now
		for !s.Due("a", next) {
			next = next.Add(time.Second)
		}
		pauses = append(pauses, next.Sub(now))
		now = next
	}
	if pauses[0] != time.Second || pauses[1] != 2*time.Second || pauses[len(pauses)-1] != longest {
		t.Fatalf("pauses %v", pauses)
	}
	if failing := now.Sub(start); failing < patience || failing > patience+longest {
		t.Fatalf("gave up after %v", failing)
	}
	s.Done("a")
	if !s.Due("a", now) || s.Failed("a", now) {
		t.Fatal("finished work must start afresh")
	}
}

func TestTimeAloneIsNotFailing(t *testing.T) {
	var s Schedule
	now := time.Now()
	for i := range enough {
		if giveUp := s.Failed("a", now.Add(time.Duration(i)*time.Hour)); giveUp != (i == enough-1) {
			t.Fatalf("try %d: give up %v", i+1, giveUp)
		}
	}
	// Any number of failures right after each of many long disconnects is not half an hour.
	s.Done("a")
	for i := range 100 {
		at := now.Add(time.Duration(i) * 8 * time.Hour)
		s.Resume(at)
		if s.Failed("a", at.Add(time.Second)) || s.Failed("a", at.Add(3*time.Second)) {
			t.Fatalf("gave up in connection %d", i+1)
		}
	}
}

func TestWaitingIsNotFailing(t *testing.T) {
	var s Schedule
	now := time.Now()
	for range 1000 {
		s.Wait("a", now, 3*time.Second)
		if s.Due("a", now.Add(2*time.Second)) || !s.Due("a", now.Add(3*time.Second)) {
			t.Fatal("a fixed pause")
		}
		now = now.Add(3 * time.Second)
	}
	if s.Failed("a", now) {
		t.Fatal("waiting counted as failing")
	}
	s.Wait("b", now.Add(3*time.Hour), time.Second)
	if len(s.items) != 1 {
		t.Fatalf("abandoned work is still remembered: %d", len(s.items))
	}
}
