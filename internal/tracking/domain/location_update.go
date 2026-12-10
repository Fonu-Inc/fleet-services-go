package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

type LocationUpdate struct {
	EventID    string
	OccurredAt time.Time
	TenantID   string
	VehicleID  string
	DeviceID   string
	// IMEI the device reported by, when it reported by one. Optional: a device
	// still being installed has no vehicle, so the IMEI is the only identifier
	// fleet can match it on.
	IMEI       string
	Latitude   float64
	Longitude  float64
	SpeedKPH   *float64
	Heading    *float64
	AccuracyM  *float64
	FixTimeRFC string
	// Protocol the vendor adapter observed the device speaking, e.g. "teltonika"
	// or "queclink". Empty when the adapter did not report one.
	Protocol string
	// Alarm is the device's own alarm for this fix (Traccar's normalised names,
	// e.g. "hardBraking"), empty when it sent none. Fleet turns harsh-driving
	// alarms into violations; only trackers with an accelerometer report them.
	Alarm string
	// Signal and battery in percent, nil when the tracker did not report them.
	SignalStrength *float64
	BatteryLevel   *float64
	// Fuel in percent of the tank, nil when not reported or not a percentage.
	FuelLevel *float64
	// OdometerM is passed on only when the device reported it.
	OdometerM *float64
}

func NewLocationUpdate(params LocationUpdate) (LocationUpdate, error) {
	if strings.TrimSpace(params.EventID) == "" {
		return LocationUpdate{}, errors.New("event id is required")
	}
	if strings.TrimSpace(params.TenantID) == "" {
		return LocationUpdate{}, errors.New("tenant id is required")
	}
	if strings.TrimSpace(params.VehicleID) == "" {
		return LocationUpdate{}, errors.New("vehicle id is required")
	}
	if strings.TrimSpace(params.DeviceID) == "" {
		return LocationUpdate{}, errors.New("device id is required")
	}
	if params.OccurredAt.IsZero() {
		return LocationUpdate{}, errors.New("occurred_at is required")
	}
	if strings.TrimSpace(params.FixTimeRFC) == "" {
		return LocationUpdate{}, errors.New("fix_time is required")
	}

	return LocationUpdate{
		EventID:        strings.TrimSpace(params.EventID),
		OccurredAt:     params.OccurredAt.UTC(),
		TenantID:       strings.TrimSpace(params.TenantID),
		VehicleID:      strings.TrimSpace(params.VehicleID),
		DeviceID:       strings.TrimSpace(params.DeviceID),
		IMEI:           strings.TrimSpace(params.IMEI),
		Latitude:       params.Latitude,
		Longitude:      params.Longitude,
		SpeedKPH:       params.SpeedKPH,
		Heading:        params.Heading,
		AccuracyM:      params.AccuracyM,
		FixTimeRFC:     strings.TrimSpace(params.FixTimeRFC),
		Protocol:       strings.TrimSpace(params.Protocol),
		Alarm:          strings.TrimSpace(params.Alarm),
		SignalStrength: params.SignalStrength,
		BatteryLevel:   params.BatteryLevel,
		FuelLevel:      params.FuelLevel,
		OdometerM:      params.OdometerM,
	}, nil
}

func (e LocationUpdate) Subject() string {
	return fmt.Sprintf("tm.%s.vehicle.location.updated", e.TenantID)
}
