package application

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
)

type deviceHeartbeatPublisher interface {
	PublishDeviceHeartbeat(context.Context, domain.DeviceHeartbeat) error
}

// locationUpdateBeginner is optional: fakes implement only PublishLocationUpdate.
type locationUpdateBeginner interface {
	BeginLocationUpdate(ctx context.Context, event domain.LocationUpdate) (ack func() error, err error)
}

func (u *IngestLocationUseCase) publishHeartbeat(ctx context.Context, command IngestLocationCommand, resolved resolvedIdentity) error {
	publisher, ok := u.publisher.(deviceHeartbeatPublisher)
	if !ok || resolved.known == nil || command.VendorReceivedAt == "" {
		return nil
	}
	receivedAt, err := time.Parse(time.RFC3339, command.VendorReceivedAt)
	if err != nil {
		return nil
	}
	heartbeat := domain.DeviceHeartbeat{
		EventID: u.idGenerator.New("evt"), TenantID: resolved.tenantID, DeviceID: resolved.deviceID,
		IMEI: command.IMEI, Protocol: command.Protocol, ReceivedAt: receivedAt,
		VehicleID:      resolved.known.VehicleUUID,
		SignalStrength: command.SignalStrength, BatteryLevel: command.BatteryLevel,
	}
	if err := publisher.PublishDeviceHeartbeat(ctx, heartbeat); err != nil {
		return fmt.Errorf("publish device heartbeat: %w: %w", ErrIngestUnavailable, err)
	}
	return nil
}

// publishAndStore overlaps the Redis writes with the bus ack, but still waits
// for the ack so a bus failure answers 503 and the vendor retries.
func (u *IngestLocationUseCase) publishAndStore(ctx context.Context, command IngestLocationCommand, update domain.LocationUpdate) error {
	ack, err := u.beginPublish(ctx, update)
	if err != nil {
		return fmt.Errorf("publish location event: %w: %w", ErrIngestUnavailable, err)
	}
	latest := LatestLocation{
		TenantID:   update.TenantID,
		VehicleID:  update.VehicleID,
		DeviceID:   update.DeviceID,
		Latitude:   update.Latitude,
		Longitude:  update.Longitude,
		SpeedKPH:   update.SpeedKPH,
		Heading:    update.Heading,
		AccuracyM:  update.AccuracyM,
		FixTimeRFC: update.FixTimeRFC,
		ObservedAt: update.OccurredAt,
		EventID:    update.EventID,
	}
	snapshot := latest
	snapshot.FuelLevel = command.FuelLevel
	snapshot.VendorPositionID = command.VendorPositionID
	if err := u.locationStore.Save(snapshot); err != nil {
		if ackErr := ack(); ackErr != nil {
			slog.Warn("location_publish_ack_failed", "tenant", update.TenantID, "vehicle", update.VehicleID, "error", ackErr)
		}
		return fmt.Errorf("save latest location: %w: %w", ErrIngestUnavailable, err)
	}
	if err := u.historyStore.Append(latest); err != nil {
		slog.Warn("location_history_append_failed", "tenant", update.TenantID, "vehicle", update.VehicleID, "error", err)
	}
	if err := ack(); err != nil {
		return fmt.Errorf("publish location event: %w: %w", ErrIngestUnavailable, err)
	}
	return nil
}

func (u *IngestLocationUseCase) beginPublish(ctx context.Context, event domain.LocationUpdate) (func() error, error) {
	if beginner, ok := u.publisher.(locationUpdateBeginner); ok {
		return beginner.BeginLocationUpdate(ctx, event)
	}
	if err := u.publisher.PublishLocationUpdate(ctx, event); err != nil {
		return nil, err
	}
	return func() error { return nil }, nil
}

// saveSample is best-effort: Redis and the bus are the source of truth.
func (u *IngestLocationUseCase) saveSample(ctx context.Context, command IngestLocationCommand, resolved resolvedIdentity, fix, observed time.Time, eventID string) {
	store := u.telemetryStore.get()
	if store == nil {
		return
	}
	err := store.SaveSample(ctx, TelemetrySample{
		TenantID:        resolved.tenantID,
		DeviceID:        resolved.deviceID,
		VehicleID:       resolved.vehicleID,
		IMEI:            command.IMEI,
		Latitude:        command.Latitude,
		Longitude:       command.Longitude,
		SpeedKPH:        command.SpeedKPH,
		Heading:         command.Heading,
		AccuracyM:       command.AccuracyM,
		BatteryLevel:    command.BatteryLevel,
		SignalStrength:  command.SignalStrength,
		FuelLevel:       command.FuelLevel,
		EngineOn:        command.EngineOn,
		ExternalPower:   command.ExternalPower,
		FirmwareVersion: command.FirmwareVersion,
		BatteryVoltage:  command.BatteryVoltage,
		PowerVoltage:    command.PowerVoltage,
		OdometerM:       command.OdometerM,
		Satellites:      command.Satellites,
		DistanceM:       command.DistanceM,
		ICCID:           command.ICCID,
		Alarm:           command.Alarm,
		NoFix:           command.NoFix,
		Protocol:        command.Protocol,
		FixTime:         &fix,
		ObservedAt:      observed,
		EventID:         eventID,
	})
	if err != nil {
		slog.Warn("telemetry_sample_save_failed", "tenant", resolved.tenantID, "device", resolved.deviceID, "error", err)
	}
}

// keepRejected stores a refused sample; asFix false marks it no_fix so it is never drawn or counted in a trip.
func (u *IngestLocationUseCase) keepRejected(ctx context.Context, command IngestLocationCommand, resolved resolvedIdentity, asFix bool) {
	now := u.clock.Now()
	fix, err := time.Parse(time.RFC3339, command.FixTime)
	if err != nil {
		fix = now
	}
	command.NoFix = command.NoFix || !asFix
	u.saveSample(ctx, command, resolved, fix, now, "")
}
