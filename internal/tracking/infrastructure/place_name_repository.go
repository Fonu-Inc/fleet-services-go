package infrastructure

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

const maxPlaceRetryDelay = 6 * time.Hour

const placeNamesSchema = `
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
`

type PostgresPlaceNameRepository struct {
	db *sql.DB
}

func NewPostgresPlaceNameRepository(db *sql.DB) *PostgresPlaceNameRepository {
	return &PostgresPlaceNameRepository{db: db}
}

func (r *PostgresPlaceNameRepository) EnsureSchema(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, placeNamesSchema); err != nil {
		return fmt.Errorf("create place_names: %w", err)
	}
	return nil
}

func placeKeyArrays(keys []application.PlaceKey) ([]int32, []int32) {
	lats, lngs := make([]int32, len(keys)), make([]int32, len(keys))
	for i, k := range keys {
		lats[i], lngs[i] = k.LatE4, k.LngE4
	}
	return lats, lngs
}

func (r *PostgresPlaceNameRepository) PlaceNames(ctx context.Context, keys []application.PlaceKey) (map[application.PlaceKey]string, error) {
	out := map[application.PlaceKey]string{}
	if len(keys) == 0 {
		return out, nil
	}
	lats, lngs := placeKeyArrays(keys)
	rows, err := r.db.QueryContext(ctx, `
WITH k AS (
    SELECT DISTINCT lat_e4, lng_e4 FROM unnest($1::int[], $2::int[]) AS t(lat_e4, lng_e4)
), queued AS (
    INSERT INTO place_names (lat_e4, lng_e4)
    SELECT lat_e4, lng_e4 FROM k
    ON CONFLICT DO NOTHING
)
SELECT p.lat_e4, p.lng_e4, p.label
FROM place_names p
JOIN k ON k.lat_e4 = p.lat_e4 AND k.lng_e4 = p.lng_e4
WHERE p.label IS NOT NULL`, lats, lngs)
	if err != nil {
		return nil, fmt.Errorf("read place names: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key application.PlaceKey
		var label string
		if err := rows.Scan(&key.LatE4, &key.LngE4, &label); err != nil {
			return nil, fmt.Errorf("scan place name: %w", err)
		}
		out[key] = label
	}
	return out, rows.Err()
}

// ClaimPendingPlaces leases a batch, so replicas sweeping at once never look up the same key twice.
func (r *PostgresPlaceNameRepository) ClaimPendingPlaces(ctx context.Context, limit int, lease time.Duration) ([]application.PlaceKey, error) {
	rows, err := r.db.QueryContext(ctx, `
UPDATE place_names p
SET next_attempt_at = now() + make_interval(secs => $2)
FROM (
    SELECT lat_e4, lng_e4 FROM place_names
    WHERE looked_up_at IS NULL AND next_attempt_at <= now()
    ORDER BY next_attempt_at
    LIMIT $1
    FOR UPDATE SKIP LOCKED
) c
WHERE p.lat_e4 = c.lat_e4 AND p.lng_e4 = c.lng_e4
RETURNING p.lat_e4, p.lng_e4`, limit, lease.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim pending places: %w", err)
	}
	defer func() { _ = rows.Close() }()
	keys := []application.PlaceKey{}
	for rows.Next() {
		var key application.PlaceKey
		if err := rows.Scan(&key.LatE4, &key.LngE4); err != nil {
			return nil, fmt.Errorf("scan pending place: %w", err)
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (r *PostgresPlaceNameRepository) SavePlaces(ctx context.Context, labels map[application.PlaceKey]string) error {
	if len(labels) == 0 {
		return nil
	}
	keys := make([]application.PlaceKey, 0, len(labels))
	values := make([]string, 0, len(labels))
	for key, label := range labels {
		keys = append(keys, key)
		values = append(values, label)
	}
	lats, lngs := placeKeyArrays(keys)
	_, err := r.db.ExecContext(ctx, `
UPDATE place_names p
SET label = NULLIF(t.label, ''), looked_up_at = now()
FROM unnest($1::int[], $2::int[], $3::text[]) AS t(lat_e4, lng_e4, label)
WHERE p.lat_e4 = t.lat_e4 AND p.lng_e4 = t.lng_e4`, lats, lngs, values)
	if err != nil {
		return fmt.Errorf("save place names: %w", err)
	}
	return nil
}

func (r *PostgresPlaceNameRepository) PlacesFailed(ctx context.Context, keys []application.PlaceKey) error {
	if len(keys) == 0 {
		return nil
	}
	lats, lngs := placeKeyArrays(keys)
	_, err := r.db.ExecContext(ctx, `
UPDATE place_names p
SET attempts = p.attempts + 1,
    next_attempt_at = now() + LEAST(make_interval(secs => $3), make_interval(mins => 1) * power(2, LEAST(p.attempts, 16)))
FROM unnest($1::int[], $2::int[]) AS t(lat_e4, lng_e4)
WHERE p.lat_e4 = t.lat_e4 AND p.lng_e4 = t.lng_e4 AND p.looked_up_at IS NULL`, lats, lngs, maxPlaceRetryDelay.Seconds())
	if err != nil {
		return fmt.Errorf("record place lookup failure: %w", err)
	}
	return nil
}
