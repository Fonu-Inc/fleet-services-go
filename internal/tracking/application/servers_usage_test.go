package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type stubUsageReader struct{ from []time.Time }

func (r *stubUsageReader) TenantUsage(_ context.Context, from, to time.Time) ([]TenantDayUsage, error) {
	if to.Sub(from) != 24*time.Hour {
		return nil, errors.New("not one day")
	}
	r.from = append(r.from, from)
	return []TenantDayUsage{{TenantID: "t1", Positions: 5, ActiveDevices: 1}, {TenantID: "t2"}}, nil
}

type stubUsageRecorder struct {
	events []ServersUsageEvent
	fail   bool
}

func (r *stubUsageRecorder) RecordServersUsage(_ context.Context, event ServersUsageEvent) error {
	if r.fail {
		return errors.New("auth is down")
	}
	r.events = append(r.events, event)
	return nil
}

type movableClock struct{ now time.Time }

func (c *movableClock) Now() time.Time { return c.now }

func TestServersUsagePostsEachFinishedLagosDayOnce(t *testing.T) {
	// 23:30 UTC is already the 23rd in Lagos.
	clock := &movableClock{now: time.Date(2026, 12, 22, 23, 30, 0, 0, time.UTC)}
	reader, recorder := &stubUsageReader{}, &stubUsageRecorder{fail: true}
	usage := NewServersUsage(reader, recorder, clock, slog.New(slog.NewTextHandler(io.Discard, nil)))

	usage.Tick(context.Background())
	recorder.fail = false
	usage.Tick(context.Background())
	usage.Tick(context.Background())
	if len(recorder.events) != 7 {
		t.Fatalf("expected seven days for the tenant with positions, got %d", len(recorder.events))
	}
	last := recorder.events[6]
	if last.SourceID != "servers:t1:2026-12-22" || last.Units != 5 || last.OccurredAt.In(lagos).Format(time.DateTime) != "2026-12-22 23:59:59" {
		t.Fatalf("unexpected last day %+v", last)
	}

	clock.now = clock.now.Add(24 * time.Hour)
	usage.Tick(context.Background())
	if len(recorder.events) != 8 || recorder.events[7].SourceID != "servers:t1:2026-12-23" {
		t.Fatalf("expected only the new day, got %+v", recorder.events[7:])
	}
}
