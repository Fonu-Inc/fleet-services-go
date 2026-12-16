package domain

import (
	"fmt"
	"time"
)

// AlarmRaised carries a device alarm whose packet was not accepted as a location fix.
type AlarmRaised struct {
	EventID          string
	OccurredAt       time.Time
	TenantID         string
	VehicleID        string
	DeviceID         string
	IMEI             string
	Alarm            string
	AlarmAt          time.Time
	VendorPositionID string
	FixTimeRFC       string
	// Latitude and Longitude are nil when the packet had no valid fix.
	Latitude  *float64
	Longitude *float64
	SpeedKPH  *float64
	Heading   *float64
}

func (e AlarmRaised) Subject() string {
	return fmt.Sprintf("tm.%s.vehicle.alarm.raised", e.TenantID)
}
