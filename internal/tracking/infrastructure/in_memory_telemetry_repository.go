package infrastructure

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

// InMemoryTelemetryRepository is a test/dev TelemetryStore with no external deps.
type InMemoryTelemetryRepository struct {
	mu      sync.RWMutex
	samples []application.TelemetrySample
}

func NewInMemoryTelemetryRepository() *InMemoryTelemetryRepository {
	return &InMemoryTelemetryRepository{}
}

func (r *InMemoryTelemetryRepository) SaveSample(_ context.Context, s application.TelemetrySample) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samples = append(r.samples, s)
	return nil
}

func (r *InMemoryTelemetryRepository) LatestSample(_ context.Context, tenantID, deviceID string) (*application.TelemetrySample, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var latest *application.TelemetrySample
	for i := range r.samples {
		s := r.samples[i]
		if s.TenantID != tenantID || s.DeviceID != deviceID {
			continue
		}
		if latest == nil || s.ObservedAt.After(latest.ObservedAt) {
			copy := s
			latest = &copy
		}
	}
	if latest == nil {
		return nil, false, nil
	}
	return latest, true, nil
}

func (r *InMemoryTelemetryRepository) SampleHistory(_ context.Context, tenantID, deviceID string, since time.Time, limit int) ([]application.TelemetrySample, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	matched := make([]application.TelemetrySample, 0)
	for _, s := range r.samples {
		if s.TenantID != tenantID || s.DeviceID != deviceID {
			continue
		}
		if s.ObservedAt.Before(since) {
			continue
		}
		matched = append(matched, s)
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ObservedAt.After(matched[j].ObservedAt)
	})
	limit = normalizeHistoryLimit(limit)
	if len(matched) > limit {
		matched = matched[:limit]
	}
	return matched, nil
}

func (r *InMemoryTelemetryRepository) Aggregates(_ context.Context, tenantID, deviceID string, since, until time.Time) (application.TelemetryAggregates, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var count int
	var min, max time.Time
	for _, s := range r.samples {
		if s.TenantID != tenantID || s.DeviceID != deviceID {
			continue
		}
		if s.ObservedAt.Before(since) || !s.ObservedAt.Before(until) {
			continue
		}
		count++
		if min.IsZero() || s.ObservedAt.Before(min) {
			min = s.ObservedAt
		}
		if s.ObservedAt.After(max) {
			max = s.ObservedAt
		}
	}

	agg := application.TelemetryAggregates{
		SampleCount: count,
		WindowStart: since.UTC().Format(time.RFC3339),
		WindowEnd:   until.UTC().Format(time.RFC3339),
	}
	if count > 1 {
		avg := max.Sub(min).Seconds() / float64(count-1)
		agg.AvgIntervalSeconds = &avg
	}
	return agg, nil
}

func (r *InMemoryTelemetryRepository) FirmwareHistory(_ context.Context, tenantID, deviceID string) ([]application.FirmwareReport, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	type span struct{ first, last time.Time }
	seen := make(map[string]*span)
	for _, s := range r.samples {
		if s.TenantID != tenantID || s.DeviceID != deviceID || s.FirmwareVersion == "" {
			continue
		}
		sp, ok := seen[s.FirmwareVersion]
		if !ok {
			seen[s.FirmwareVersion] = &span{first: s.ObservedAt, last: s.ObservedAt}
			continue
		}
		if s.ObservedAt.Before(sp.first) {
			sp.first = s.ObservedAt
		}
		if s.ObservedAt.After(sp.last) {
			sp.last = s.ObservedAt
		}
	}

	reports := make([]application.FirmwareReport, 0, len(seen))
	for version, sp := range seen {
		reports = append(reports, application.FirmwareReport{
			Version:   version,
			FirstSeen: sp.first.UTC().Format(time.RFC3339),
			LastSeen:  sp.last.UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(reports, func(i, j int) bool {
		return reports[i].LastSeen > reports[j].LastSeen
	})
	return reports, nil
}

func (r *InMemoryTelemetryRepository) deviceSamplesSince(tenantID, deviceID string, since time.Time) []application.TelemetrySample {
	r.mu.RLock()
	defer r.mu.RUnlock()
	matched := make([]application.TelemetrySample, 0)
	for _, s := range r.samples {
		if s.TenantID == tenantID && s.DeviceID == deviceID && !s.ObservedAt.Before(since) {
			matched = append(matched, s)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].ObservedAt.Before(matched[j].ObservedAt) })
	return matched
}

func (r *InMemoryTelemetryRepository) BucketedHistory(_ context.Context, tenantID, deviceID string, since time.Time, bucket time.Duration) ([]application.TelemetrySample, error) {
	type acc struct {
		signal, battery    float64
		signals, batteries int
	}
	byBucket := map[time.Time]*acc{}
	order := []time.Time{}
	for _, s := range r.deviceSamplesSince(tenantID, deviceID, since) {
		key := s.ObservedAt.Truncate(bucket)
		a, ok := byBucket[key]
		if !ok {
			a = &acc{}
			byBucket[key] = a
			order = append(order, key)
		}
		if s.SignalStrength != nil {
			a.signal += *s.SignalStrength
			a.signals++
		}
		if s.BatteryLevel != nil {
			a.battery += *s.BatteryLevel
			a.batteries++
		}
	}
	out := make([]application.TelemetrySample, 0, len(order))
	for _, key := range order {
		a := byBucket[key]
		s := application.TelemetrySample{TenantID: tenantID, DeviceID: deviceID, ObservedAt: key}
		if a.signals > 0 {
			v := a.signal / float64(a.signals)
			s.SignalStrength = &v
		}
		if a.batteries > 0 {
			v := a.battery / float64(a.batteries)
			s.BatteryLevel = &v
		}
		out = append(out, s)
	}
	return out, nil
}

func (r *InMemoryTelemetryRepository) LastReconnect(_ context.Context, tenantID, deviceID string, since time.Time, gap time.Duration) (time.Time, bool, error) {
	samples := r.deviceSamplesSince(tenantID, deviceID, since)
	if len(samples) == 0 {
		return time.Time{}, false, nil
	}
	for i := len(samples) - 1; i > 0; i-- {
		if samples[i].ObservedAt.Sub(samples[i-1].ObservedAt) > gap {
			return samples[i].ObservedAt, true, nil
		}
	}
	return samples[0].ObservedAt, false, nil
}
