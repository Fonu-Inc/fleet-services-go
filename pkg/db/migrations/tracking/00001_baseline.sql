-- Baseline schema for the tracking service, in its own TimescaleDB database.
--
-- This is the schema the EnsureSchema methods create, written out in full with
-- every later ADD COLUMN and index restated, so a database created by an older
-- binary is upgraded to the same shape. Every statement is idempotent.
--
-- The extension is installed once by an administrator, not by the service: the
-- service's role is not a superuser, so CREATE EXTENSION would fail here and
-- must not be attempted. The check below turns a missing extension into one
-- clear error instead of a cascade of "function does not exist".

-- +goose Up

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'timescaledb') THEN
        RAISE EXCEPTION 'timescaledb extension is not installed in this database; an administrator must run: CREATE EXTENSION IF NOT EXISTS timescaledb;';
    END IF;
END
$$;
-- +goose StatementEnd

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
    protocol TEXT NOT NULL DEFAULT '',
    battery_voltage DOUBLE PRECISION NULL,
    power_voltage DOUBLE PRECISION NULL,
    odometer_m DOUBLE PRECISION NULL,
    iccid TEXT NOT NULL DEFAULT '',
    alarm TEXT NOT NULL DEFAULT '',
    no_fix BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS tracking_quarantine (
    imei TEXT PRIMARY KEY,
    first_seen_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    message_count BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active',
    handled_at TIMESTAMPTZ NULL
);

-- Columns added after the first release. On a current database these are
-- no-ops; on a database created by an older binary they bring the tables up to
-- the definitions above.
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS protocol TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS battery_voltage DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS power_voltage DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS odometer_m DOUBLE PRECISION NULL;
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS iccid TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS alarm TEXT NOT NULL DEFAULT '';
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS no_fix BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE tracking_quarantine ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE tracking_quarantine ADD COLUMN IF NOT EXISTS handled_at TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS idx_telemetry_device_time
    ON telemetry_samples (tenant_id, device_id, observed_at DESC);

CREATE INDEX IF NOT EXISTS idx_telemetry_vehicle_time
    ON telemetry_samples (tenant_id, vehicle_id, observed_at);

CREATE INDEX IF NOT EXISTS idx_telemetry_device_firmware
    ON telemetry_samples (tenant_id, device_id, firmware_version);

CREATE INDEX IF NOT EXISTS idx_tracking_quarantine_last_seen
    ON tracking_quarantine (last_seen_at DESC);

-- 1-day chunks keep recent device-detail queries scanning a small slice instead
-- of a default week-sized chunk under high write rates.
SELECT create_hypertable('telemetry_samples', 'observed_at',
    chunk_time_interval => INTERVAL '1 day', if_not_exists => TRUE);

-- Retention matches the 90 days the service used to pass to EnsureSchema.
SELECT add_retention_policy('telemetry_samples', make_interval(days => 90), if_not_exists => TRUE);

-- Compress cold chunks so history/aggregate reads hit less disk while ingest
-- keeps writing uncompressed recent chunks.
--
-- This is conditional on purpose: TimescaleDB refuses to change compression
-- settings once the hypertable has compressed chunks, and the migration runs
-- on databases that have been compressing for months. Skipping instead of
-- altering keeps a live database from failing (and rolling back) the whole
-- baseline. When compression is already on, an operator's settings are kept;
-- the policy call below is still made with if_not_exists, so re-running this
-- file neither duplicates the policy nor changes the chunk strategy.
-- +goose StatementBegin
DO $$
DECLARE
    compression_on BOOLEAN;
    current_segmentby TEXT;
    current_orderby TEXT;
BEGIN
    SELECT compression_enabled INTO compression_on
    FROM timescaledb_information.hypertables
    WHERE hypertable_name = 'telemetry_samples';

    IF COALESCE(compression_on, FALSE) THEN
        SELECT COALESCE(string_agg(attname, ',' ORDER BY segmentby_column_index), '')
        INTO current_segmentby
        FROM timescaledb_information.compression_settings
        WHERE hypertable_name = 'telemetry_samples'
          AND segmentby_column_index IS NOT NULL;

        SELECT COALESCE(string_agg(attname || CASE WHEN orderby_asc THEN ' ASC' ELSE ' DESC' END,
                                  ',' ORDER BY orderby_column_index), '')
        INTO current_orderby
        FROM timescaledb_information.compression_settings
        WHERE hypertable_name = 'telemetry_samples'
          AND orderby_column_index IS NOT NULL;

        IF current_segmentby = 'tenant_id,device_id' AND current_orderby = 'observed_at DESC' THEN
            RAISE NOTICE 'telemetry_samples already compresses with tenant_id,device_id / observed_at DESC; settings unchanged';
        ELSE
            RAISE NOTICE 'telemetry_samples already compresses with segmentby=%, orderby=%; settings unchanged (this migration would have used tenant_id,device_id / observed_at DESC)',
                current_segmentby, current_orderby;
        END IF;
    ELSE
        ALTER TABLE telemetry_samples SET (
            timescaledb.compress,
            timescaledb.compress_segmentby = 'tenant_id,device_id',
            timescaledb.compress_orderby = 'observed_at DESC'
        );
    END IF;
END
$$;
-- +goose StatementEnd

SELECT add_compression_policy('telemetry_samples', INTERVAL '7 days', if_not_exists => TRUE);
