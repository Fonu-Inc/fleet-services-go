package infrastructure

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

const (
	asyncTelemetryWriteTimeout = 2 * time.Second
	telemetryDropLogEvery      = 5 * time.Second
)

type AsyncTelemetryStore struct {
	inner   application.TelemetryStore
	workers chan struct{}
	log     *slog.Logger
	drops   throttledWarning
}

func NewAsyncTelemetryStore(inner application.TelemetryStore, maxInFlight int, log *slog.Logger) *AsyncTelemetryStore {
	if maxInFlight <= 0 {
		maxInFlight = 64
	}
	return &AsyncTelemetryStore{
		inner:   inner,
		workers: make(chan struct{}, maxInFlight),
		log:     log,
		drops:   throttledWarning{every: telemetryDropLogEvery},
	}
}

func (a *AsyncTelemetryStore) recordDrop(deviceID string) {
	if a.log == nil {
		return
	}
	if dropped, ok := a.drops.due(); ok {
		a.log.Warn("telemetry_sample_dropped", "device_id", deviceID, "dropped_since_last_log", dropped)
	}
}

func (a *AsyncTelemetryStore) SaveSample(_ context.Context, sample application.TelemetrySample) error {
	select {
	case a.workers <- struct{}{}:
		go func() {
			defer func() { <-a.workers }()
			ctx, cancel := context.WithTimeout(context.Background(), asyncTelemetryWriteTimeout)
			defer cancel()
			_ = a.inner.SaveSample(ctx, sample) // the inner store logs its own failures, throttled
		}()
	default:
		// shortcut: drop under backpressure; live path already persisted in Redis/NATS
		a.recordDrop(sample.DeviceID)
	}
	return nil
}

func (a *AsyncTelemetryStore) LatestSample(ctx context.Context, tenantID, deviceID string) (*application.TelemetrySample, bool, error) {
	return a.inner.LatestSample(ctx, tenantID, deviceID)
}

func (a *AsyncTelemetryStore) SampleHistory(ctx context.Context, tenantID, deviceID string, since time.Time, limit int) ([]application.TelemetrySample, error) {
	return a.inner.SampleHistory(ctx, tenantID, deviceID, since, limit)
}

func (a *AsyncTelemetryStore) Aggregates(ctx context.Context, tenantID, deviceID string, since, until time.Time) (application.TelemetryAggregates, error) {
	return a.inner.Aggregates(ctx, tenantID, deviceID, since, until)
}

func (a *AsyncTelemetryStore) FirmwareHistory(ctx context.Context, tenantID, deviceID string) ([]application.FirmwareReport, error) {
	return a.inner.FirmwareHistory(ctx, tenantID, deviceID)
}

func (a *AsyncTelemetryStore) BucketedHistory(ctx context.Context, tenantID, deviceID string, since time.Time, bucket time.Duration) ([]application.TelemetrySample, error) {
	inner, ok := a.inner.(application.BucketedTelemetryStore)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	return inner.BucketedHistory(ctx, tenantID, deviceID, since, bucket)
}

func (a *AsyncTelemetryStore) LastReconnect(ctx context.Context, tenantID, deviceID string, since time.Time, gap time.Duration) (time.Time, bool, error) {
	inner, ok := a.inner.(application.ReconnectStore)
	if !ok {
		return time.Time{}, false, errors.ErrUnsupported
	}
	return inner.LastReconnect(ctx, tenantID, deviceID, since, gap)
}
