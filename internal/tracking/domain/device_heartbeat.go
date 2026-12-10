package domain

import "time"

// DeviceHeartbeat records a report without a fresh GPS position.
type DeviceHeartbeat struct {
	EventID, TenantID, DeviceID, IMEI, Protocol string
	ReceivedAt                                  time.Time
	SignalStrength, BatteryLevel                *float64
}
