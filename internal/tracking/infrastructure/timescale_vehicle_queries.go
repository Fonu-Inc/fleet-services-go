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

// DailyDriving sums each vehicle's fixes per calendar day in timeZone. Trips and driving
// time follow application.FindTrips, so they match the Trips screen: all time inside a
// trip is driving, traffic and short stops included, and a trip crossing midnight is
// split at the day boundary. Distance is the moving hops (application.DrivingMovingKPH);
// idle is a stop outside any trip with the engine on. A night trip starts between 22:00
// and 05:00 local time.
func (r *TimescaleTelemetryRepository) DailyDriving(ctx context.Context, tenantID string, vehicleIDs []string, from, to time.Time, timeZone string) ([]application.DailyDriving, error) {
	rows, err := r.db.QueryContext(ctx, `
WITH base AS (
  SELECT vehicle_id, observed_at, latitude, longitude, speed_kph, COALESCE(engine_on, false) AS engine,
         lag(observed_at) OVER w AS pat, lag(latitude) OVER w AS plat, lag(longitude) OVER w AS plng
    FROM telemetry_samples
   WHERE tenant_id = $1 AND vehicle_id = ANY($2) AND observed_at >= $3 AND observed_at < $4 AND NOT no_fix
  WINDOW w AS (PARTITION BY vehicle_id ORDER BY observed_at)
), legs AS (
  SELECT vehicle_id, observed_at, pat, speed_kph, engine,
         EXTRACT(EPOCH FROM observed_at - pat) / 60 AS dmin,
         CASE WHEN plat IS NULL THEN 0 ELSE 2 * 6371 * asin(sqrt(
           power(sin(radians(latitude - plat) / 2), 2) +
           cos(radians(plat)) * cos(radians(latitude)) * power(sin(radians(longitude - plng) / 2), 2))) END AS km
    FROM base
), counted AS (
  SELECT vehicle_id, observed_at, pat, engine, dmin, km,
         COALESCE(dmin > 0 AND dmin <= $5 AND km / (dmin / 60) <= $6, false) AS counted,
         COALESCE(speed_kph, CASE WHEN dmin > 0 THEN km / (dmin / 60) ELSE 0 END) AS spd
    FROM legs
), hops AS (
  SELECT *, counted AND spd >= $7 AS moving,
         -- A trip's slow tail ends at the first uncounted hop, as in FindTrips.
         SUM(CASE WHEN dmin > 0 AND NOT counted THEN 1 ELSE 0 END) OVER (PARTITION BY vehicle_id ORDER BY observed_at) AS run
    FROM counted
), moves AS (
  SELECT vehicle_id, observed_at, pat, km, run,
         CASE WHEN observed_at - lag(observed_at) OVER (PARTITION BY vehicle_id ORDER BY observed_at) <= $9 * interval '1 minute'
              THEN 0 ELSE 1 END AS starts
    FROM hops WHERE moving
), numbered AS (
  SELECT *, SUM(starts) OVER (PARTITION BY vehicle_id ORDER BY observed_at) AS trip FROM moves
), moved AS (
  SELECT vehicle_id, trip, MIN(pat) AS started, MAX(observed_at) AS last_move, SUM(km) AS km,
         (array_agg(run ORDER BY observed_at DESC))[1] AS run
    FROM numbered GROUP BY 1, 2 HAVING SUM(km) >= $10
), trips AS (
  SELECT m.vehicle_id, m.started, COALESCE(MAX(h.observed_at), m.last_move) AS ended
    FROM moved m
    LEFT JOIN hops h ON h.vehicle_id = m.vehicle_id AND h.run = m.run AND h.counted
     AND h.observed_at > m.last_move AND h.observed_at <= m.last_move + $9 * interval '1 minute'
   GROUP BY m.vehicle_id, m.trip, m.started, m.last_move
), trip_days AS (
  SELECT t.vehicle_id, d::date AS day, (d = date_trunc('day', t.started AT TIME ZONE $8)) AS first_day,
         EXTRACT(HOUR FROM t.started AT TIME ZONE $8) AS start_hour,
         EXTRACT(EPOCH FROM LEAST(t.ended, (d + interval '1 day') AT TIME ZONE $8) - GREATEST(t.started, d AT TIME ZONE $8)) / 60 AS mins
    FROM trips t,
         generate_series(date_trunc('day', t.started AT TIME ZONE $8), date_trunc('day', t.ended AT TIME ZONE $8), interval '1 day') d
), driving AS (
  SELECT vehicle_id, day, SUM(mins) AS driving, COUNT(*) FILTER (WHERE first_day) AS trips,
         COUNT(*) FILTER (WHERE first_day AND (start_hour >= 22 OR start_hour < 5)) AS night
    FROM trip_days GROUP BY 1, 2
), stops AS (
  -- Stopped hops with the engine on, and the trips in one ordered pass: a stop inside a trip is driving.
  SELECT vehicle_id, at, dmin, max(ended) OVER (PARTITION BY vehicle_id ORDER BY at, kind) AS reach, kind
    FROM (SELECT vehicle_id, observed_at AS at, dmin, NULL::timestamptz AS ended, 0 AS kind
            FROM hops WHERE counted AND NOT moving AND engine
          UNION ALL
          SELECT vehicle_id, started, NULL, ended, 1 FROM trips) e
), idle AS (
  SELECT vehicle_id, (at AT TIME ZONE $8)::date AS day, SUM(dmin) AS idle
    FROM stops WHERE kind = 0 AND (reach IS NULL OR reach < at) GROUP BY 1, 2
), usage AS (
  SELECT vehicle_id, (observed_at AT TIME ZONE $8)::date AS day, SUM(CASE WHEN moving THEN km ELSE 0 END) AS km
    FROM hops GROUP BY 1, 2
)
SELECT u.vehicle_id, to_char(u.day, 'YYYY-MM-DD'), round(u.km::numeric, 1)::float8, round(COALESCE(d.driving, 0)::numeric, 1)::float8,
       round(COALESCE(i.idle, 0)::numeric, 1)::float8, COALESCE(d.trips, 0), COALESCE(d.night, 0)
  FROM usage u LEFT JOIN driving d ON d.vehicle_id = u.vehicle_id AND d.day = u.day
  LEFT JOIN idle i ON i.vehicle_id = u.vehicle_id AND i.day = u.day
 ORDER BY u.vehicle_id, u.day`,
		tenantID, vehicleIDs, from, to,
		application.DrivingMaxHop.Minutes(), float64(application.DrivingJumpKPH), float64(application.DrivingMovingKPH), timeZone,
		application.TripBreak.Minutes(), application.MinTripKM)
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

// PlaybackSamples reads every sample of a vehicle in [from, to), fix or not, after
// `after` when set, on the (tenant_id, vehicle_id, observed_at) index.
func (r *TimescaleTelemetryRepository) PlaybackSamples(ctx context.Context, tenantID, vehicleID string, from, to time.Time, after *time.Time, limit int) ([]application.PlaybackSample, error) {
	var afterArg, limitArg any
	if after != nil {
		afterArg = *after
	}
	if limit > 0 {
		limitArg = limit
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT observed_at, latitude, longitude, speed_kph, heading, engine_on, power_voltage, external_power, battery_level, no_fix, alarm
		   FROM telemetry_samples
		  WHERE tenant_id = $1 AND vehicle_id = $2 AND observed_at >= $3 AND observed_at < $4
		    AND ($5::timestamptz IS NULL OR observed_at > $5)
		  ORDER BY observed_at ASC LIMIT $6::bigint`,
		tenantID, vehicleID, from, to, afterArg, limitArg,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	samples := []application.PlaybackSample{}
	for rows.Next() {
		var s application.PlaybackSample
		var speed, heading, power, battery sql.NullFloat64
		var engine, supplied sql.NullBool
		if err := rows.Scan(&s.At, &s.Lat, &s.Lng, &speed, &heading, &engine, &power, &supplied, &battery, &s.NoFix, &s.Alarm); err != nil {
			return nil, err
		}
		s.SpeedKPH, s.Heading, s.PowerV, s.BatteryPct = floatPtr(speed), floatPtr(heading), floatPtr(power), floatPtr(battery)
		if engine.Valid {
			s.EngineOn = &engine.Bool
		}
		if supplied.Valid {
			s.ExtPower = &supplied.Bool
		}
		samples = append(samples, s)
	}
	return samples, rows.Err()
}

// LatestStates reads each vehicle's newest sample since `since`, one index probe per
// vehicle, and the newest non-null value of each partial reading since `readingsSince`.
func (r *TimescaleTelemetryRepository) LatestStates(ctx context.Context, tenantID string, vehicleIDs []string, since, readingsSince time.Time) (map[string]application.VehicleLatestState, error) {
	states := make(map[string]application.VehicleLatestState, len(vehicleIDs))
	if len(vehicleIDs) == 0 {
		return states, nil
	}
	known := func(column string) string {
		return `LEFT JOIN LATERAL (
		   SELECT ` + column + ` AS value, observed_at AS at FROM telemetry_samples
		    WHERE tenant_id = $1 AND vehicle_id = v.id AND observed_at >= $4 AND ` + column + ` IS NOT NULL
		    ORDER BY observed_at DESC LIMIT 1
		 ) ` + column + `_known ON true`
	}
	rows, err := r.db.QueryContext(ctx,
		`SELECT s.*,
		        engine_on_known.value, engine_on_known.at,
		        battery_level_known.value, battery_level_known.at,
		        signal_strength_known.value, signal_strength_known.at,
		        power_voltage_known.value, power_voltage_known.at,
		        battery_voltage_known.value, battery_voltage_known.at,
		        satellites_known.value, satellites_known.at,
		        external_power_known.value, external_power_known.at
		   FROM unnest($2::text[]) AS v(id)
		  CROSS JOIN LATERAL (
		    SELECT `+telemetryColumns+` FROM telemetry_samples
		     WHERE tenant_id = $1 AND vehicle_id = v.id AND observed_at >= $3
		     ORDER BY observed_at DESC LIMIT 1
		  ) s
		  `+known("engine_on")+`
		  `+known("battery_level")+`
		  `+known("signal_strength")+`
		  `+known("power_voltage")+`
		  `+known("battery_voltage")+`
		  `+known("satellites")+`
		  `+known("external_power"),
		tenantID, vehicleIDs, since, readingsSince,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var engine, supplied sql.NullBool
		var engineAt, batteryAt, signalAt, powerAt, batteryVAt, satAt, suppliedAt sql.NullTime
		var battery, signal, power, batteryV, sat sql.NullFloat64
		tail := []any{&engine, &engineAt, &battery, &batteryAt, &signal, &signalAt, &power, &powerAt, &batteryV, &batteryVAt, &sat, &satAt, &supplied, &suppliedAt}
		s, err := scanSample(prefixScanner{rows: rows, tail: tail})
		if err != nil {
			return nil, err
		}
		state := application.VehicleLatestState{Sample: s}
		if engine.Valid && engineAt.Valid {
			state.EngineOn = &application.Known[bool]{Value: engine.Bool, At: engineAt.Time}
		}
		if supplied.Valid && suppliedAt.Valid {
			state.ExternalPower = &application.Known[bool]{Value: supplied.Bool, At: suppliedAt.Time}
		}
		state.BatteryLevel = knownFloat(battery, batteryAt)
		state.SignalStrength = knownFloat(signal, signalAt)
		state.PowerVoltage = knownFloat(power, powerAt)
		state.BatteryVoltage = knownFloat(batteryV, batteryVAt)
		state.Satellites = knownFloat(sat, satAt)
		states[s.VehicleID] = state
	}
	return states, rows.Err()
}

func knownFloat(v sql.NullFloat64, at sql.NullTime) *application.Known[float64] {
	if !v.Valid || !at.Valid {
		return nil
	}
	return &application.Known[float64]{Value: v.Float64, At: at.Time}
}

// prefixScanner lets scanSample read the leading sample columns of a wider row.
type prefixScanner struct {
	rows *sql.Rows
	tail []any
}

func (p prefixScanner) Scan(dest ...any) error {
	return p.rows.Scan(append(dest, p.tail...)...)
}
