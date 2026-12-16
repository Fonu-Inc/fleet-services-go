-- Whether the vehicle's power feeds the tracker, as Traccar reports it ("charge"), for
-- trackers that send no supply voltage (GT06).

-- +goose Up
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS external_power BOOLEAN NULL;
