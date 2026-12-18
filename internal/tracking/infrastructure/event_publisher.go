package infrastructure

import (
	"context"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

type EventPublisher struct {
	bus eventbus.EventBus
}

func NewEventPublisher(bus eventbus.EventBus) *EventPublisher {
	return &EventPublisher{bus: bus}
}

func (p *EventPublisher) locationEnvelope(event domain.LocationUpdate) eventbus.EventEnvelope {
	envelope := eventbus.EventEnvelope{
		ID:         event.EventID,
		Type:       "vehicle.location.updated",
		Version:    1,
		OccurredAt: event.OccurredAt,
		TenantID:   event.TenantID,
		Data: map[string]any{
			"vehicle_id": event.VehicleID,
			"device_id":  event.DeviceID,
			"imei":       event.IMEI,
			"lat":        event.Latitude,
			"lng":        event.Longitude,
			"speed_kph":  event.SpeedKPH,
			"heading":    event.Heading,
			"accuracy_m": event.AccuracyM,
			"fix_time":   event.FixTimeRFC,
			"protocol":   event.Protocol,
		},
	}
	if event.Alarm != "" {
		envelope.Data["alarm"] = event.Alarm
	}
	putDeviceHealth(envelope.Data, event.SignalStrength, event.BatteryLevel)
	if event.FuelLevel != nil {
		envelope.Data["fuel_level"] = *event.FuelLevel
	}
	if event.OdometerM != nil {
		envelope.Data["odometer_m"] = *event.OdometerM
	}
	if event.VendorPositionID != "" {
		envelope.Data["vendor_position_id"] = event.VendorPositionID
	}
	if !event.ReceivedAt.IsZero() {
		envelope.Data["received_at"] = event.ReceivedAt.UTC().Format(time.RFC3339Nano)
	}
	return envelope
}

type beginPublisher interface {
	BeginPublish(ctx context.Context, subject string, envelope eventbus.EventEnvelope) (func() error, error)
}

type beginCorePublisher interface {
	BeginPublishCore(ctx context.Context, subject string, envelope eventbus.EventEnvelope) (func() error, error)
}

func (p *EventPublisher) PublishLocationUpdate(ctx context.Context, event domain.LocationUpdate) error {
	ack, err := p.BeginLocationUpdate(ctx, event)
	if err != nil {
		return err
	}
	return ack()
}

// BeginLocationUpdate starts the publish so the caller's Redis writes overlap the ack.
func (p *EventPublisher) BeginLocationUpdate(ctx context.Context, event domain.LocationUpdate) (func() error, error) {
	envelope := p.locationEnvelope(event)
	if bp, ok := p.bus.(beginCorePublisher); ok {
		return bp.BeginPublishCore(ctx, event.Subject(), envelope)
	}
	if bp, ok := p.bus.(beginPublisher); ok {
		return bp.BeginPublish(ctx, event.Subject(), envelope)
	}
	if err := p.bus.Publish(ctx, event.Subject(), envelope); err != nil {
		return nil, err
	}
	return func() error { return nil }, nil
}

func (p *EventPublisher) PublishAlertTriggered(ctx context.Context, event domain.AlertTriggered) error {
	return p.bus.Publish(ctx, event.Subject(), eventbus.EventEnvelope{
		ID:         event.EventID,
		Type:       "alert.triggered",
		Version:    1,
		OccurredAt: event.OccurredAt,
		TenantID:   event.TenantID,
		Data: map[string]any{
			"alert_id":   event.AlertID,
			"alert_type": event.AlertType,
			"severity":   event.Severity,
			"vehicle_id": event.VehicleID,
			"job_id":     event.JobID,
			"details":    event.Details,
		},
	})
}

func (p *EventPublisher) PublishRoadMatched(ctx context.Context, event domain.RoadMatched) error {
	return p.bus.Publish(ctx, event.Subject(), eventbus.EventEnvelope{
		ID:         event.EventID,
		Type:       "vehicle.road.matched",
		Version:    1,
		OccurredAt: event.OccurredAt,
		TenantID:   event.TenantID,
		Data: map[string]any{
			"vehicle_id":          event.VehicleID,
			"device_id":           event.DeviceID,
			"fix_time":            event.FixTimeRFC,
			"lat":                 event.Latitude,
			"lng":                 event.Longitude,
			"speed_kph":           event.SpeedKPH,
			"road_class":          event.RoadClass,
			"road_name":           event.RoadName,
			"osm_speed_limit_kph": event.OSMSpeedLimitKPH,
			"way_id":              event.WayID,
		},
	})
}

func alarmEnvelope(event domain.AlarmRaised) eventbus.EventEnvelope {
	data := map[string]any{
		"vehicle_id": event.VehicleID,
		"device_id":  event.DeviceID,
		"imei":       event.IMEI,
		"alarm":      event.Alarm,
		"alarm_at":   event.AlarmAt.UTC().Format(time.RFC3339Nano),
	}
	if event.VendorPositionID != "" {
		data["vendor_position_id"] = event.VendorPositionID
	}
	if event.FixTimeRFC != "" {
		data["fix_time"] = event.FixTimeRFC
	}
	if event.Latitude != nil && event.Longitude != nil {
		data["lat"], data["lng"] = *event.Latitude, *event.Longitude
		if event.SpeedKPH != nil {
			data["speed_kph"] = *event.SpeedKPH
		}
		if event.Heading != nil {
			data["heading"] = *event.Heading
		}
	}
	return eventbus.EventEnvelope{
		ID: event.EventID, Type: "vehicle.alarm.raised", Version: 1,
		OccurredAt: event.OccurredAt, TenantID: event.TenantID, Data: data,
	}
}

func (p *EventPublisher) PublishAlarmRaised(ctx context.Context, event domain.AlarmRaised) error {
	return p.bus.Publish(ctx, event.Subject(), alarmEnvelope(event))
}

func (p *EventPublisher) PublishDeviceHeartbeat(ctx context.Context, heartbeat domain.DeviceHeartbeat) error {
	data := map[string]any{"device_id": heartbeat.DeviceID, "imei": heartbeat.IMEI, "protocol": heartbeat.Protocol}
	if heartbeat.VehicleID != "" {
		data["vehicle_id"] = heartbeat.VehicleID
	}
	putDeviceHealth(data, heartbeat.SignalStrength, heartbeat.BatteryLevel)
	return p.bus.Publish(ctx, "tm."+heartbeat.TenantID+".device.heartbeat.received", eventbus.EventEnvelope{
		ID: heartbeat.EventID, TenantID: heartbeat.TenantID, Version: 1,
		Type: "device.heartbeat.received", OccurredAt: heartbeat.ReceivedAt,
		Data: data,
	})
}

func putDeviceHealth(data map[string]any, signal, battery *float64) {
	if signal != nil {
		data["signal_strength"] = *signal
	}
	if battery != nil {
		data["battery_level"] = *battery
	}
}
