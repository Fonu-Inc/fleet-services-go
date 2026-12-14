package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

func (r *TimescaleTelemetryRepository) LatestSample(ctx context.Context, tenantID, deviceID string) (*application.TelemetrySample, bool, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+telemetryColumns+` FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 ORDER BY observed_at DESC LIMIT 1`,
		tenantID, deviceID,
	)
	sample, err := scanSample(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &sample, true, nil
}

func normalizeHistoryLimit(limit int) int {
	if limit <= 0 || limit > 5000 {
		return 1000
	}
	return limit
}

func (r *TimescaleTelemetryRepository) SampleHistory(ctx context.Context, tenantID, deviceID string, since time.Time, limit int) ([]application.TelemetrySample, error) {
	limit = normalizeHistoryLimit(limit)
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+telemetryColumns+` FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 AND observed_at >= $3
		 ORDER BY observed_at DESC LIMIT $4`,
		tenantID, deviceID, since, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	samples := make([]application.TelemetrySample, 0, limit)
	for rows.Next() {
		sample, err := scanSample(rows)
		if err != nil {
			return nil, err
		}
		samples = append(samples, sample)
	}
	return samples, rows.Err()
}

func (r *TimescaleTelemetryRepository) BucketedHistory(ctx context.Context, tenantID, deviceID string, since time.Time, bucket time.Duration) ([]application.TelemetrySample, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT to_timestamp(floor(EXTRACT(EPOCH FROM observed_at)::double precision / $4::double precision) * $4::double precision) AS bucket,
		        AVG(signal_strength), AVG(battery_level),
		        COALESCE(AVG(latitude) FILTER (WHERE NOT no_fix), 0), COALESCE(AVG(longitude) FILTER (WHERE NOT no_fix), 0)
		 FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 AND observed_at >= $3
		 GROUP BY bucket ORDER BY bucket ASC`,
		tenantID, deviceID, since, bucket.Seconds(),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	samples := []application.TelemetrySample{}
	for rows.Next() {
		s := application.TelemetrySample{TenantID: tenantID, DeviceID: deviceID}
		var signal, battery sql.NullFloat64
		if err := rows.Scan(&s.ObservedAt, &signal, &battery, &s.Latitude, &s.Longitude); err != nil {
			return nil, err
		}
		s.SignalStrength = floatPtr(signal)
		s.BatteryLevel = floatPtr(battery)
		samples = append(samples, s)
	}
	return samples, rows.Err()
}

func (r *TimescaleTelemetryRepository) LastReconnect(ctx context.Context, tenantID, deviceID string, since time.Time, gap time.Duration) (time.Time, bool, error) {
	var at time.Time
	var reconnected bool
	err := r.db.QueryRowContext(ctx,
		`SELECT observed_at, prev IS NOT NULL FROM (
		   SELECT observed_at, LAG(observed_at) OVER (ORDER BY observed_at) AS prev
		   FROM telemetry_samples
		   WHERE tenant_id = $1 AND device_id = $2 AND observed_at >= $3
		 ) t
		 WHERE prev IS NULL OR observed_at - prev > make_interval(secs => $4::double precision)
		 ORDER BY observed_at DESC LIMIT 1`,
		tenantID, deviceID, since, gap.Seconds(),
	).Scan(&at, &reconnected)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return at, reconnected, nil
}

func (r *TimescaleTelemetryRepository) Aggregates(ctx context.Context, tenantID, deviceID string, since, until time.Time) (application.TelemetryAggregates, error) {
	var count int
	var span sql.NullFloat64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        EXTRACT(EPOCH FROM (MAX(observed_at) - MIN(observed_at)))
		 FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 AND observed_at >= $3 AND observed_at < $4`,
		tenantID, deviceID, since, until,
	).Scan(&count, &span)
	if err != nil {
		return application.TelemetryAggregates{}, err
	}

	agg := application.TelemetryAggregates{
		SampleCount: count,
		WindowStart: since.UTC().Format(time.RFC3339),
		WindowEnd:   until.UTC().Format(time.RFC3339),
	}
	if count > 1 && span.Valid {
		avg := span.Float64 / float64(count-1)
		agg.AvgIntervalSeconds = &avg
	}
	return agg, nil
}

func (r *TimescaleTelemetryRepository) FirmwareHistory(ctx context.Context, tenantID, deviceID string) ([]application.FirmwareReport, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT firmware_version, MIN(observed_at), MAX(observed_at)
		 FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 AND firmware_version <> ''
		 GROUP BY firmware_version ORDER BY MAX(observed_at) DESC`,
		tenantID, deviceID,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	reports := make([]application.FirmwareReport, 0)
	for rows.Next() {
		var version string
		var first, last time.Time
		if err := rows.Scan(&version, &first, &last); err != nil {
			return nil, err
		}
		reports = append(reports, application.FirmwareReport{
			Version:   version,
			FirstSeen: first.UTC().Format(time.RFC3339),
			LastSeen:  last.UTC().Format(time.RFC3339),
		})
	}
	return reports, rows.Err()
}
