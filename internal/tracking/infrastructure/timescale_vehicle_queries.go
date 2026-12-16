package infrastructure

import (
	"context"
	"database/sql"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

func (r *TimescaleTelemetryRepository) VehicleTrack(ctx context.Context, tenantID, vehicleID string, from, to time.Time, limit int) ([]application.TrackPoint, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT observed_at, latitude, longitude FROM telemetry_samples
		 WHERE tenant_id = $1 AND vehicle_id = $2 AND observed_at >= $3 AND observed_at <= $4 AND NOT no_fix
		 ORDER BY observed_at ASC LIMIT $5`,
		tenantID, vehicleID, from, to, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	points := []application.TrackPoint{}
	for rows.Next() {
		var p application.TrackPoint
		if err := rows.Scan(&p.At, &p.Latitude, &p.Longitude); err != nil {
			return nil, err
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

const trailBucketSeconds = 30

func (r *TimescaleTelemetryRepository) VehicleTracks(ctx context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string][]application.TrackPoint, error) {
	tracks := make(map[string][]application.TrackPoint, len(vehicleIDs))
	if len(vehicleIDs) == 0 {
		return tracks, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT ON (vehicle_id, floor(extract(epoch FROM observed_at) / $4))
		        vehicle_id, observed_at, latitude, longitude
		 FROM telemetry_samples
		 WHERE tenant_id = $1 AND vehicle_id = ANY($2) AND observed_at >= $3 AND NOT no_fix
		 ORDER BY vehicle_id, floor(extract(epoch FROM observed_at) / $4), observed_at`,
		tenantID, vehicleIDs, since, trailBucketSeconds,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var vehicleID string
		var p application.TrackPoint
		if err := rows.Scan(&vehicleID, &p.At, &p.Latitude, &p.Longitude); err != nil {
			return nil, err
		}
		tracks[vehicleID] = append(tracks[vehicleID], p)
	}
	return tracks, rows.Err()
}

// DailyDriving sums each vehicle's fixes per Lagos day. A hop counts only when
// the fixes are at most 10 minutes apart and not a GPS jump: moving (5 km/h or
// more) adds distance and driving time, stopped with the engine on adds idle
// time. A trip starts at a moving fix with no moving fix in the 10 minutes before
// it; a night trip starts between 22:00 and 05:00.
func (r *TimescaleTelemetryRepository) DailyDriving(ctx context.Context, tenantID string, vehicleIDs []string, from, to time.Time) ([]application.DailyDriving, error) {
	rows, err := r.db.QueryContext(ctx, `
WITH base AS (
  SELECT vehicle_id, observed_at, latitude, longitude, COALESCE(speed_kph, 0) AS spd, COALESCE(engine_on, false) AS engine,
         lag(observed_at) OVER w AS pat, lag(latitude) OVER w AS plat, lag(longitude) OVER w AS plng
    FROM telemetry_samples
   WHERE tenant_id = $1 AND vehicle_id = ANY($2) AND observed_at >= $3 AND observed_at < $4 AND NOT no_fix
  WINDOW w AS (PARTITION BY vehicle_id ORDER BY observed_at)
), hops AS (
  SELECT vehicle_id, observed_at, spd, engine,
         EXTRACT(EPOCH FROM observed_at - pat) / 60 AS dmin,
         CASE WHEN plat IS NULL THEN 0 ELSE 2 * 6371 * asin(sqrt(
           power(sin(radians(latitude - plat) / 2), 2) +
           cos(radians(plat)) * cos(radians(latitude)) * power(sin(radians(longitude - plng) / 2), 2))) END AS km
    FROM base
), usage AS (
  SELECT vehicle_id, (observed_at AT TIME ZONE 'Africa/Lagos')::date AS day,
         SUM(CASE WHEN dmin > 0 AND dmin <= 10 AND spd >= 5 AND km / (dmin / 60) <= 200 THEN km ELSE 0 END) AS km,
         SUM(CASE WHEN dmin > 0 AND dmin <= 10 AND spd >= 5 THEN dmin ELSE 0 END) AS driving,
         SUM(CASE WHEN dmin > 0 AND dmin <= 10 AND spd < 5 AND engine THEN dmin ELSE 0 END) AS idle
    FROM hops GROUP BY 1, 2
), moving AS (
  SELECT vehicle_id, observed_at, lag(observed_at) OVER (PARTITION BY vehicle_id ORDER BY observed_at) AS pmove
    FROM base WHERE spd >= 5
), trips AS (
  SELECT vehicle_id, (observed_at AT TIME ZONE 'Africa/Lagos')::date AS day, COUNT(*) AS trips,
         COUNT(*) FILTER (WHERE EXTRACT(HOUR FROM observed_at AT TIME ZONE 'Africa/Lagos') >= 22
                             OR EXTRACT(HOUR FROM observed_at AT TIME ZONE 'Africa/Lagos') < 5) AS night
    FROM moving WHERE pmove IS NULL OR observed_at - pmove > interval '10 minutes'
   GROUP BY 1, 2
)
SELECT u.vehicle_id, to_char(u.day, 'YYYY-MM-DD'), round(u.km::numeric, 1)::float8, round(u.driving::numeric, 1)::float8,
       round(u.idle::numeric, 1)::float8, COALESCE(t.trips, 0), COALESCE(t.night, 0)
  FROM usage u LEFT JOIN trips t ON t.vehicle_id = u.vehicle_id AND t.day = u.day
 ORDER BY u.vehicle_id, u.day`,
		tenantID, vehicleIDs, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []application.DailyDriving{}
	for rows.Next() {
		var d application.DailyDriving
		if err := rows.Scan(&d.VehicleID, &d.Date, &d.DistanceKM, &d.DrivingMinutes, &d.IdleMinutes, &d.Trips, &d.NightTrips); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (r *TimescaleTelemetryRepository) VehicleTrace(ctx context.Context, tenantID, vehicleID string, from, to time.Time, limit int) ([]application.TracePoint, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT observed_at, latitude, longitude, speed_kph, heading, engine_on FROM telemetry_samples
		 WHERE tenant_id = $1 AND vehicle_id = $2 AND observed_at >= $3 AND observed_at < $4 AND NOT no_fix
		 ORDER BY observed_at ASC LIMIT $5`,
		tenantID, vehicleID, from, to, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	points := []application.TracePoint{}
	for rows.Next() {
		var p application.TracePoint
		var speed, heading sql.NullFloat64
		var engine sql.NullBool
		if err := rows.Scan(&p.At, &p.Lat, &p.Lng, &speed, &heading, &engine); err != nil {
			return nil, err
		}
		p.SpeedKPH, p.Heading = floatPtr(speed), floatPtr(heading)
		if engine.Valid {
			p.EngineOn = &engine.Bool
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

func (r *TimescaleTelemetryRepository) LatestSamples(ctx context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string]application.TelemetrySample, error) {
	latest := make(map[string]application.TelemetrySample, len(vehicleIDs))
	if len(vehicleIDs) == 0 {
		return latest, nil
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT DISTINCT ON (vehicle_id) `+telemetryColumns+` FROM telemetry_samples
		 WHERE tenant_id = $1 AND vehicle_id = ANY($2) AND observed_at >= $3
		 ORDER BY vehicle_id, observed_at DESC`,
		tenantID, vehicleIDs, since,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		s, err := scanSample(rows)
		if err != nil {
			return nil, err
		}
		latest[s.VehicleID] = s
	}
	return latest, rows.Err()
}
