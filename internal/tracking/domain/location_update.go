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
	// IMEI is the only identifier fleet can match a device still being installed on.
	IMEI       string
	Latitude   float64
	Longitude  float64
	SpeedKPH   *float64
	Heading    *float64
	AccuracyM  *float64
	FixTimeRFC string
	Protocol   string
	// Alarm uses Traccar's names (e.g. "hardBraking"); fleet turns harsh-driving alarms into violations.
	Alarm          string
	SignalStrength *float64
	BatteryLevel   *float64
	FuelLevel      *float64
	OdometerM      *float64
	// VendorPositionID and ReceivedAt (zero when unknown) let consumers dedupe against vehicle.alarm.raised.
	VendorPositionID string
	ReceivedAt       time.Time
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
		EventID:          strings.TrimSpace(params.EventID),
		OccurredAt:       params.OccurredAt.UTC(),
		TenantID:         strings.TrimSpace(params.TenantID),
		VehicleID:        strings.TrimSpace(params.VehicleID),
		DeviceID:         strings.TrimSpace(params.DeviceID),
		IMEI:             strings.TrimSpace(params.IMEI),
		Latitude:         params.Latitude,
		Longitude:        params.Longitude,
		SpeedKPH:         params.SpeedKPH,
		Heading:          params.Heading,
		AccuracyM:        params.AccuracyM,
		FixTimeRFC:       strings.TrimSpace(params.FixTimeRFC),
		Protocol:         strings.TrimSpace(params.Protocol),
		Alarm:            strings.TrimSpace(params.Alarm),
		SignalStrength:   params.SignalStrength,
		BatteryLevel:     params.BatteryLevel,
		FuelLevel:        params.FuelLevel,
		OdometerM:        params.OdometerM,
		VendorPositionID: strings.TrimSpace(params.VendorPositionID),
		ReceivedAt:       params.ReceivedAt.UTC(),
	}, nil
}

func (e LocationUpdate) Subject() string {
	return fmt.Sprintf("tm.%s.vehicle.location.updated", e.TenantID)
}
