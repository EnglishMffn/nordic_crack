package state

import (
	"sync"
	"time"
)

type Metrics struct {
	SpeedKmh   float64
	InclinePct float64
	DistanceM  float64
	Elapsed    time.Duration
	Updated    time.Time
}

type Store struct {
	mu      sync.Mutex
	current Metrics
	subs    []chan Metrics
}

func (s *Store) Set(m Metrics) {
	s.mu.Lock()
	s.current = m
	subs := make([]chan Metrics, len(s.subs))
	copy(subs, s.subs)
	s.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- m:
		default:
		}
	}
}

func (s *Store) Get() Metrics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Subscribe returns a buffered channel that receives a copy of Metrics on every
// Set call. Slow readers miss updates (non-blocking send into a 4-deep buffer).
func (s *Store) Subscribe() <-chan Metrics {
	ch := make(chan Metrics, 4)
	s.mu.Lock()
	s.subs = append(s.subs, ch)
	s.mu.Unlock()
	return ch
}
