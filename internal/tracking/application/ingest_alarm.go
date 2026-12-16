package application

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
)

type alarmRaisedPublisher interface {
	PublishAlarmRaised(context.Context, domain.AlarmRaised) error
}

func vendorReceivedAt(command IngestLocationCommand) (time.Time, bool) {
	if command.VendorReceivedAt == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, command.VendorReceivedAt)
	if err != nil {
		return time.Time{}, false
	}
	return at.UTC(), true
}

// raiseSkippedAlarm publishes the alarm of a packet that is not becoming a location update.
func (u *IngestLocationUseCase) raiseSkippedAlarm(ctx context.Context, command IngestLocationCommand, resolved resolvedIdentity) error {
	alarm := strings.TrimSpace(command.Alarm)
	if alarm == "" {
		return nil
	}
	publisher, ok := u.publisher.(alarmRaisedPublisher)
	if !ok {
		return nil
	}
	now := u.clock.Now().UTC()
	alarmAt, ok := vendorReceivedAt(command)
	if !ok {
		alarmAt = now
	}
	event := domain.AlarmRaised{
		EventID:          u.idGenerator.New("evt"),
		OccurredAt:       now,
		TenantID:         resolved.tenantID,
		VehicleID:        resolved.vehicleID,
		DeviceID:         resolved.deviceID,
		IMEI:             command.IMEI,
		Alarm:            alarm,
		AlarmAt:          alarmAt,
		VendorPositionID: command.VendorPositionID,
		FixTimeRFC:       strings.TrimSpace(command.FixTime),
	}
	if !command.NoFix && validCoordinates(command.Latitude, command.Longitude) {
		lat, lng := command.Latitude, command.Longitude
		event.Latitude, event.Longitude = &lat, &lng
		event.SpeedKPH, event.Heading = command.SpeedKPH, command.Heading
	}
	if err := publisher.PublishAlarmRaised(ctx, event); err != nil {
		return fmt.Errorf("publish alarm: %w: %w", ErrIngestUnavailable, err)
	}
	return nil
}
