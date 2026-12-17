-- Names for trip start and end points, keyed by the point rounded to 4 decimals (about 11 m).
-- A row with looked_up_at NULL is waiting for the place-name sweep; label stays NULL when
-- Valhalla found no named road or state there.

-- +goose Up
CREATE TABLE IF NOT EXISTS place_names (
    lat_e4 INTEGER NOT NULL,
    lng_e4 INTEGER NOT NULL,
    label TEXT NULL,
    looked_up_at TIMESTAMPTZ NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (lat_e4, lng_e4)
);

CREATE INDEX IF NOT EXISTS idx_place_names_pending
    ON place_names (next_attempt_at)
    WHERE looked_up_at IS NULL;
