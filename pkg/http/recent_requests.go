package httpx

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type RequestSnapshot struct {
	Method   string
	Path     string
	Status   int
	TenantID string
	At       time.Time
}

func (s RequestSnapshot) String() string {
	tenant := s.TenantID
	if tenant == "" {
		tenant = "-"
	}
	return fmt.Sprintf("%s  %s %s -> %d (tenant=%s)", s.At.Format(time.RFC3339), s.Method, s.Path, s.Status, tenant)
}

// RecentRequests holds the last few requests of the whole process, every tenant's.
type RecentRequests struct {
	mu    sync.Mutex
	items []RequestSnapshot
	max   int
}

func NewRecentRequests(max int) *RecentRequests {
	if max <= 0 {
		max = 3
	}
	return &RecentRequests{max: max}
}

func (r *RecentRequests) Add(s RequestSnapshot) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.items = append(r.items, s)
	if len(r.items) > r.max {
		r.items = r.items[len(r.items)-r.max:]
	}
}

// Snapshot returns the recorded requests, oldest first.
func (r *RecentRequests) Snapshot() []RequestSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]RequestSnapshot, len(r.items))
	copy(out, r.items)
	return out
}

func formatRecentRequests(snapshots []RequestSnapshot) string {
	if len(snapshots) == 0 {
		return "(no prior requests recorded)"
	}
	lines := make([]string, len(snapshots))
	for i, s := range snapshots {
		lines[i] = s.String()
	}
	return strings.Join(lines, "\n")
}
