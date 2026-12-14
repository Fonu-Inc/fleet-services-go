package domain

import (
	"fmt"
	"time"
)

// RoadMatched is published apart from the location update so a slow match never delays the live map.
type RoadMatched struct {
	EventID          string
	OccurredAt       time.Time
	TenantID         string
	VehicleID        string
	DeviceID         string
	FixTimeRFC       string
	Latitude         float64
	Longitude        float64
	SpeedKPH         float64
	RoadClass        string
	RoadName         string
	OSMSpeedLimitKPH *int
	WayID            int64
}

func (e RoadMatched) Subject() string {
	return fmt.Sprintf("tm.%s.vehicle.road.matched", e.TenantID)
}
