-- Distance the device has covered as Traccar computes it ("totalDistance"), kept apart
-- from odometer_m, which now holds only a device-reported vehicle odometer.

-- +goose Up
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS distance_m DOUBLE PRECISION NULL;
