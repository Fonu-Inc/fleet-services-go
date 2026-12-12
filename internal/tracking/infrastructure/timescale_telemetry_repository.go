package infrastructure

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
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

CREATE INDEX IF NOT EXISTS idx_telemetry_device_time
    ON telemetry_samples (tenant_id, device_id, observed_at DESC);

CREATE INDEX IF NOT EXISTS idx_telemetry_vehicle_time
    ON telemetry_samples (tenant_id, vehicle_id, observed_at);

CREATE INDEX IF NOT EXISTS idx_telemetry_device_firmware
    ON telemetry_samples (tenant_id, device_id, firmware_version);
`

type TimescaleTelemetryRepository struct {
	db            *sql.DB
	log           *slog.Logger
	retentionDays int

	// A saturated pool fails every queued sample. Logging each failure turns a
	// DB outage into a log flood, which can block the ingest path on stdout
	// under 1k VU; keep one warning per interval with a suppressed count.
	logMu              sync.Mutex
	lastFailureLog     time.Time
	suppressedFailures int
}

func NewTimescaleTelemetryRepository(db *sql.DB, log *slog.Logger, retentionDays int) *TimescaleTelemetryRepository {
	return &TimescaleTelemetryRepository{db: db, log: log, retentionDays: retentionDays}
}

const telemetryFailureLogEvery = 5 * time.Second

func (r *TimescaleTelemetryRepository) logSaveFailure(deviceID string, err error) {
	if r.log == nil {
		return
	}
	r.logMu.Lock()
	r.suppressedFailures++
	if time.Since(r.lastFailureLog) < telemetryFailureLogEvery {
		r.logMu.Unlock()
		return
	}
	suppressed := r.suppressedFailures
	r.suppressedFailures = 0
	r.lastFailureLog = time.Now()
	r.logMu.Unlock()

	r.log.Warn("telemetry_sample_save_failed", "device_id", deviceID, "error", err.Error(), "suppressed_since_last_log", suppressed)
}

// EnsureSchema creates the table + indexes (mandatory) then promotes it to a
// hypertable and attaches a retention policy (best-effort). The best-effort step
// lets the same code run against a plain Postgres in local dev, where the table
// simply degrades to a regular relation.
func (r *TimescaleTelemetryRepository) EnsureSchema(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, telemetrySamplesSchema); err != nil {
		return err
	}

	// 1-day chunks keep recent device-detail queries scanning a small slice
	// instead of a default week-sized chunk under high write rates.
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

	// Compress cold chunks so history/aggregate reads hit less disk while
	// ingest keeps writing uncompressed recent chunks.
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

func (r *TimescaleTelemetryRepository) SaveSample(ctx context.Context, s application.TelemetrySample) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO telemetry_samples (
    tenant_id, device_id, vehicle_id, imei, observed_at, fix_time,
    latitude, longitude, speed_kph, heading, accuracy_m,
    battery_level, signal_strength, fuel_level, engine_on, firmware_version, event_id, protocol,
    battery_voltage, power_voltage, odometer_m, iccid, alarm, no_fix
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)`,
		s.TenantID, s.DeviceID, s.VehicleID, s.IMEI, s.ObservedAt, nullTime(s.FixTime),
		s.Latitude, s.Longitude, nullFloat(s.SpeedKPH), nullFloat(s.Heading), nullFloat(s.AccuracyM),
		nullFloat(s.BatteryLevel), nullFloat(s.SignalStrength), nullFloat(s.FuelLevel), nullBool(s.EngineOn),
		s.FirmwareVersion, s.EventID, s.Protocol,
		nullFloat(s.BatteryVoltage), nullFloat(s.PowerVoltage), nullFloat(s.OdometerM), s.ICCID, s.Alarm, s.NoFix,
	)
	if err != nil {
		// Surfaced here because the ingest caller intentionally discards the error to
		// keep the live path non-failing; this is the only observability for a
		// persistent write failure (disk/connection/schema drift). Rate-limited so
		// a pool outage cannot turn into a log flood.
		r.logSaveFailure(s.DeviceID, err)
	}
	return err
}

const telemetryColumns = `tenant_id, device_id, vehicle_id, imei, observed_at, fix_time,
    latitude, longitude, speed_kph, heading, accuracy_m,
    battery_level, signal_strength, fuel_level, engine_on, firmware_version, event_id, protocol,
    battery_voltage, power_voltage, odometer_m, iccid, alarm, no_fix`

func (r *TimescaleTelemetryRepository) LatestSample(ctx context.Context, tenantID, deviceID string) (*application.TelemetrySample, bool, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+telemetryColumns+` FROM telemetry_samples
		 WHERE tenant_id = $1 AND device_id = $2 ORDER BY observed_at DESC LIMIT 1`,
		tenantID, deviceID,
	)
	sample, err := scanSample(row)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &sample, true, nil
}

// normalizeHistoryLimit bounds a requested history page: unset/oversized → 1000.
// Shared by both stores so the in-memory test store matches SQL semantics.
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
	defer rows.Close()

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
	defer rows.Close()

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
	if err == sql.ErrNoRows {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return at, reconnected, nil
}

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
	defer rows.Close()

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

// trailBucketSeconds thins a map trail to one point per bucket per vehicle.
const trailBucketSeconds = 30

// VehicleTracks reads several vehicles' positions since a moment, oldest first,
// one point per 30 seconds so an hour of many vehicles stays a small payload.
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
	defer rows.Close()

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

func (r *TimescaleTelemetryRepository) Aggregates(ctx context.Context, tenantID, deviceID string, since, until time.Time) (application.TelemetryAggregates, error) {
	var count int
	var span sql.NullFloat64 // seconds between first and last sample in window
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
	defer rows.Close()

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

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSample(row rowScanner) (application.TelemetrySample, error) {
	var s application.TelemetrySample
	var fixTime sql.NullTime
	var speed, heading, accuracy, battery, signal, fuel, batteryV, powerV, odometer sql.NullFloat64
	var engineOn sql.NullBool

	if err := row.Scan(
		&s.TenantID, &s.DeviceID, &s.VehicleID, &s.IMEI, &s.ObservedAt, &fixTime,
		&s.Latitude, &s.Longitude, &speed, &heading, &accuracy,
		&battery, &signal, &fuel, &engineOn, &s.FirmwareVersion, &s.EventID, &s.Protocol,
		&batteryV, &powerV, &odometer, &s.ICCID, &s.Alarm, &s.NoFix,
	); err != nil {
		return application.TelemetrySample{}, err
	}

	if fixTime.Valid {
		s.FixTime = &fixTime.Time
	}
	s.SpeedKPH = floatPtr(speed)
	s.Heading = floatPtr(heading)
	s.AccuracyM = floatPtr(accuracy)
	s.BatteryLevel = floatPtr(battery)
	s.SignalStrength = floatPtr(signal)
	s.FuelLevel = floatPtr(fuel)
	s.BatteryVoltage = floatPtr(batteryV)
	s.PowerVoltage = floatPtr(powerV)
	s.OdometerM = floatPtr(odometer)
	if engineOn.Valid {
		s.EngineOn = &engineOn.Bool
	}
	return s, nil
}

func nullFloat(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func nullBool(v *bool) sql.NullBool {
	if v == nil {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: *v, Valid: true}
}

func nullTime(v *time.Time) sql.NullTime {
	if v == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *v, Valid: true}
}

func floatPtr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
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
	defer rows.Close()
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
