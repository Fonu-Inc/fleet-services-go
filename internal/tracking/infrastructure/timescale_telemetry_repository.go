package infrastructure

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
)

const telemetryFailureLogEvery = 5 * time.Second

type TimescaleTelemetryRepository struct {
	db            *sql.DB
	log           *slog.Logger
	retentionDays int
	saveFailures  throttledWarning
}

func NewTimescaleTelemetryRepository(db *sql.DB, log *slog.Logger, retentionDays int) *TimescaleTelemetryRepository {
	return &TimescaleTelemetryRepository{db: db, log: log, retentionDays: retentionDays, saveFailures: throttledWarning{every: telemetryFailureLogEvery}}
}

func (r *TimescaleTelemetryRepository) logSaveFailure(deviceID string, err error) {
	if r.log == nil {
		return
	}
	if suppressed, ok := r.saveFailures.due(); ok {
		r.log.Warn("telemetry_sample_save_failed", "device_id", deviceID, "error", err.Error(), "suppressed_since_last_log", suppressed)
	}
}

func (r *TimescaleTelemetryRepository) SaveSample(ctx context.Context, s application.TelemetrySample) error {
	_, err := r.db.ExecContext(ctx, `
INSERT INTO telemetry_samples (
    tenant_id, device_id, vehicle_id, imei, observed_at, fix_time,
    latitude, longitude, speed_kph, heading, accuracy_m,
    battery_level, signal_strength, fuel_level, engine_on, firmware_version, event_id, protocol,
    battery_voltage, power_voltage, odometer_m, iccid, alarm, no_fix, satellites, distance_m, external_power
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27)`,
		s.TenantID, s.DeviceID, s.VehicleID, s.IMEI, s.ObservedAt, nullTime(s.FixTime),
		s.Latitude, s.Longitude, nullFloat(s.SpeedKPH), nullFloat(s.Heading), nullFloat(s.AccuracyM),
		nullFloat(s.BatteryLevel), nullFloat(s.SignalStrength), nullFloat(s.FuelLevel), nullBool(s.EngineOn),
		s.FirmwareVersion, s.EventID, s.Protocol,
		nullFloat(s.BatteryVoltage), nullFloat(s.PowerVoltage), nullFloat(s.OdometerM), s.ICCID, s.Alarm, s.NoFix, nullFloat(s.Satellites), nullFloat(s.DistanceM), nullBool(s.ExternalPower),
	)
	if err != nil {
		r.logSaveFailure(s.DeviceID, err)
		return fmt.Errorf("insert telemetry sample: %w", err)
	}
	return nil
}

const telemetryColumns = `tenant_id, device_id, vehicle_id, imei, observed_at, fix_time,
    latitude, longitude, speed_kph, heading, accuracy_m,
    battery_level, signal_strength, fuel_level, engine_on, firmware_version, event_id, protocol,
    battery_voltage, power_voltage, odometer_m, iccid, alarm, no_fix, satellites, distance_m, external_power`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSample(row rowScanner) (application.TelemetrySample, error) {
	var s application.TelemetrySample
	var fixTime sql.NullTime
	var speed, heading, accuracy, battery, signal, fuel, batteryV, powerV, odometer, satellites, distance sql.NullFloat64
	var engineOn, externalPower sql.NullBool

	if err := row.Scan(
		&s.TenantID, &s.DeviceID, &s.VehicleID, &s.IMEI, &s.ObservedAt, &fixTime,
		&s.Latitude, &s.Longitude, &speed, &heading, &accuracy,
		&battery, &signal, &fuel, &engineOn, &s.FirmwareVersion, &s.EventID, &s.Protocol,
		&batteryV, &powerV, &odometer, &s.ICCID, &s.Alarm, &s.NoFix, &satellites, &distance, &externalPower,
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
	s.Satellites = floatPtr(satellites)
	s.DistanceM = floatPtr(distance)
	if engineOn.Valid {
		s.EngineOn = &engineOn.Bool
	}
	if externalPower.Valid {
		s.ExternalPower = &externalPower.Bool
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

// TenantUsage counts each tenant's positions and reporting devices in [from, to).
func (r *TimescaleTelemetryRepository) TenantUsage(ctx context.Context, from, to time.Time) ([]application.TenantDayUsage, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT tenant_id, COUNT(*), COUNT(DISTINCT device_id)
		   FROM telemetry_samples
		  WHERE observed_at >= $1 AND observed_at < $2
		  GROUP BY tenant_id`, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var usage []application.TenantDayUsage
	for rows.Next() {
		var tenant application.TenantDayUsage
		if err := rows.Scan(&tenant.TenantID, &tenant.Positions, &tenant.ActiveDevices); err != nil {
			return nil, err
		}
		usage = append(usage, tenant)
	}
	return usage, rows.Err()
}
