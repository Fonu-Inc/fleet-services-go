-- Satellites in view, as Traccar reports them ("sat"), for the live map's GPS quality.

-- +goose Up
ALTER TABLE telemetry_samples ADD COLUMN IF NOT EXISTS satellites DOUBLE PRECISION NULL;

