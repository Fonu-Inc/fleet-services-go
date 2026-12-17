package infrastructure

import (
	"context"
	"fmt"
)

const telemetrySamplesSchema = `
CREATE TABLE IF NOT EXISTS telemetry_samples (
    tenant_id TEXT NOT NULL,
    device_id TEXT NOT NULL,
    vehicle_id TEXT NOT NULL DEFAULT '',
    imei TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL,
    fix_time TIMESTAMPTZ NULL,
    latitude DOUBLE PRECISION NOT NULL,
    longitude DOUBLE PRECISION NOT NULL,
    speed_kph DOUBLE PRECISION NULL,
    heading DOUBLE PRECISION NULL,
    accuracy_m DOUBLE PRECISION NULL,
    battery_level DOUBLE PRECISION NULL,
    signal_strength DOUBLE PRECISION NULL,
    fuel_level DOUBLE PRECISION NULL,
    engine_on BOOLEAN NULL,
    firmware_version TEXT NOT NULL DEFAULT '',
    event_id TEXT NOT NULL DEFAULT '',
    protocol TEXT NOT NULL DEFAULT ''
);

ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS protocol TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS battery_voltage DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS power_voltage DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS odometer_m DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS iccid TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS alarm TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS no_fix BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS satellites DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS distance_m DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS external_power BOOLEAN NULL;

CREATE INDEX IF NOT EXISTS idx_telemetry_device_time
    ON telemetry_samples (tenant_id, device_id, observed_at DESC);

CREATE INDEX IF NOT EXISTS idx_telemetry_vehicle_time
    ON telemetry_samples (tenant_id, vehicle_id, observed_at);

CREATE INDEX IF NOT EXISTS idx_telemetry_device_firmware
    ON telemetry_samples (tenant_id, device_id, firmware_version);
`

// EnsureSchema requires the table; Timescale steps are best-effort so plain Postgres in local dev works.
func (r *TimescaleTelemetryRepository) EnsureSchema(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, telemetrySamplesSchema); err != nil {
		return fmt.Errorf("create telemetry_samples: %w", err)
	}

	if _, err := r.db.ExecContext(ctx,
		`SELECT create_hypertable('telemetry_samples', 'observed_at',
			chunk_time_interval => INTERVAL '1 day', if_not_exists => TRUE)`,
	); err != nil {
		r.log.Warn("telemetry_hypertable_skipped", "error", err.Error())
		return nil
	}

	if r.retentionDays > 0 {
		if _, err := r.db.ExecContext(ctx,
			`SELECT add_retention_policy('telemetry_samples', make_interval(days => $1), if_not_exists => TRUE)`,
			r.retentionDays,
		); err != nil {
			r.log.Warn("telemetry_retention_skipped", "error", err.Error())
		}
		// add_retention_policy keeps an existing policy as is, so move its drop_after to the configured value.
		if _, err := r.db.ExecContext(ctx,
			`SELECT alter_job(job_id, config => jsonb_set(config, '{drop_after}', to_jsonb(make_interval(days => $1)::text)))
			   FROM timescaledb_information.jobs
			  WHERE proc_name = 'policy_retention' AND hypertable_name = 'telemetry_samples'
			    AND config->>'drop_after' IS DISTINCT FROM make_interval(days => $1)::text`,
			r.retentionDays,
		); err != nil {
			r.log.Warn("telemetry_retention_update_skipped", "error", err.Error())
		}
	}

	if _, err := r.db.ExecContext(ctx, `
ALTER TABLE telemetry_samples SET (
  timescaledb.compress,
  timescaledb.compress_segmentby = 'tenant_id,device_id',
  timescaledb.compress_orderby = 'observed_at DESC'
)`); err != nil {
		r.log.Warn("telemetry_compress_skipped", "error", err.Error())
	} else if _, err := r.db.ExecContext(ctx,
		`SELECT add_compression_policy('telemetry_samples', INTERVAL '7 days', if_not_exists => TRUE)`,
	); err != nil {
		r.log.Warn("telemetry_compress_policy_skipped", "error", err.Error())
	}
	return nil
}
