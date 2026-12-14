package infrastructure

import (
	"sync"
	"time"
)

// throttledWarning logs a failure that repeats at ingest rate once per interval, so an outage cannot flood stdout.
type throttledWarning struct {
	every      time.Duration
	mu         sync.Mutex
	last       time.Time
	suppressed int
}

func (t *throttledWarning) due() (int, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.suppressed++
	if time.Since(t.last) < t.every {
		return 0, false
	}
	count := t.suppressed
	t.suppressed = 0
	t.last = time.Now()
	return count, true
}
