package application

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

const (
	serversUsageCheck   = time.Hour
	serversUsageCatchUp = 7
)

// TenantDayUsage is one tenant's telemetry for a day.
type TenantDayUsage struct {
	TenantID      string
	Positions     int64
	ActiveDevices int64
}

type TelemetryUsageReader interface {
	TenantUsage(ctx context.Context, from, to time.Time) ([]TenantDayUsage, error)
}

type ServersUsageEvent struct {
	TenantID   string
	Units      int64
	OccurredAt time.Time
	SourceID   string
	Details    map[string]any
}

type ServersUsageRecorder interface {
	RecordServersUsage(ctx context.Context, event ServersUsageEvent) error
}

// ServersUsage posts one cost row per tenant for each finished Lagos day. Daily, because positions are
// dropped after two weeks. Source ids are per tenant and day, so replicas and retries may all post.
type ServersUsage struct {
	usage    TelemetryUsageReader
	recorder ServersUsageRecorder
	clock    Clock
	log      *slog.Logger
	posted   time.Time
}

func NewServersUsage(usage TelemetryUsageReader, recorder ServersUsageRecorder, clock Clock, log *slog.Logger) *ServersUsage {
	return &ServersUsage{usage: usage, recorder: recorder, clock: clock, log: log}
}

var lagos = time.FixedZone("WAT", 60*60)

func (s *ServersUsage) Run(ctx context.Context) {
	s.Tick(ctx)
	for sleepCtx(ctx, serversUsageCheck) {
		s.Tick(ctx)
	}
}

// Tick posts every finished day not yet posted, up to a week back; a failed day is tried again next time.
func (s *ServersUsage) Tick(ctx context.Context) {
	now := s.clock.Now().In(lagos)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, lagos)
	day := today.AddDate(0, 0, -serversUsageCatchUp)
	if s.posted.After(day) {
		day = s.posted
	}
	for ; day.Before(today); day = day.AddDate(0, 0, 1) {
		if err := s.post(ctx, day); err != nil {
			s.log.Warn("servers_usage_failed", "day", day.Format(time.DateOnly), "error", err.Error())
			return
		}
		s.posted = day.AddDate(0, 0, 1)
	}
}

func (s *ServersUsage) post(ctx context.Context, day time.Time) error {
	end := day.AddDate(0, 0, 1)
	tenants, err := s.usage.TenantUsage(ctx, day, end)
	if err != nil {
		return fmt.Errorf("count telemetry: %w", err)
	}
	failed := 0
	for _, tenant := range tenants {
		tenantID := strings.TrimSpace(tenant.TenantID)
		if tenantID == "" || tenant.Positions <= 0 {
			continue
		}
		err := s.recorder.RecordServersUsage(ctx, ServersUsageEvent{
			TenantID:   tenantID,
			Units:      tenant.Positions,
			OccurredAt: end.Add(-time.Second),
			SourceID:   "servers:" + tenantID + ":" + day.Format(time.DateOnly),
			Details:    map[string]any{"day": day.Format(time.DateOnly), "activeDevices": tenant.ActiveDevices},
		})
		if err != nil {
			failed++
			s.log.Warn("servers_usage_record_failed", "tenant", tenantID, "error", err.Error())
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d tenants not recorded", failed, len(tenants))
	}
	return nil
}
