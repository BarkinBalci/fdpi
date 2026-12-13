package proxy

import "sync/atomic"

// Stats counts connections. It deliberately keeps no list of sites: fdpi
// must never hold a record of where someone went.
type Stats struct {
	total  atomic.Uint64
	failed atomic.Uint64
}

func (s *Stats) record(err error) {
	s.total.Add(1)
	if err != nil {
		s.failed.Add(1)
	}
}

// Counts returns how many connections fdpi handled, and how many failed.
func (s *Stats) Counts() (total, failed uint64) {
	return s.total.Load(), s.failed.Load()
}
