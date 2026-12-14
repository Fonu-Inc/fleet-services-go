package domain

import "time"

type DeviceHeartbeat struct {
	EventID, TenantID, DeviceID, IMEI, Protocol string
	ReceivedAt                                  time.Time
	SignalStrength, BatteryLevel                *float64
}
