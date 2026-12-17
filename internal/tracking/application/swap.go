package application

import "sync/atomic"

// swap holds a dependency that can be wired in after start-up, e.g. once Timescale is reachable.
type swap[T any] struct{ p atomic.Pointer[T] }

func (s *swap[T]) set(v T) { s.p.Store(&v) }

func (s *swap[T]) get() (v T) {
	if p := s.p.Load(); p != nil {
		return *p
	}
	return v
}
