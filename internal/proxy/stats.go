package proxy

import (
	"sync"
	"time"
)

// Event is one connection the proxy handled. Events live in memory only and
// are gone when fdpi exits.
type Event struct {
	Time time.Time `json:"time"`
	Host string    `json:"host"`
	Err  string    `json:"err,omitempty"`
}

const recentEvents = 50

// Stats counts connections and keeps the most recent ones for the control
// page.
type Stats struct {
	mu     sync.Mutex
	total  uint64
	failed uint64
	recent [recentEvents]Event
	next   int
	filled bool
}

func (s *Stats) record(host string, err error) {
	e := Event{Time: time.Now(), Host: host}
	if err != nil {
		e.Err = err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total++
	if err != nil {
		s.failed++
	}
	s.recent[s.next] = e
	s.next = (s.next + 1) % recentEvents
	if s.next == 0 {
		s.filled = true
	}
}

// Snapshot returns the counters and the recent events, newest first.
func (s *Stats) Snapshot() (total, failed uint64, recent []Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.next
	if s.filled {
		n = recentEvents
	}
	recent = make([]Event, 0, n)
	for i := 1; i <= n; i++ {
		recent = append(recent, s.recent[(s.next-i+recentEvents)%recentEvents])
	}
	return s.total, s.failed, recent
}

// Clear forgets the recent events (the counters stay).
func (s *Stats) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recent = [recentEvents]Event{}
	s.next, s.filled = 0, false
}
