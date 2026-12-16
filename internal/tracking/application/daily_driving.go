package application

import (
	"context"
	"errors"
	"time"
)

type DailyDriving struct {
	VehicleID      string  `json:"vehicle_id"`
	Date           string  `json:"date"`
	DistanceKM     float64 `json:"distance_km"`
	DrivingMinutes float64 `json:"driving_minutes"`
	IdleMinutes    float64 `json:"idle_minutes"`
	Trips          int     `json:"trips"`
	NightTrips     int     `json:"night_trips"`
}

type DailyDrivingStore interface {
	// DailyDriving groups by calendar day in timeZone, an IANA name.
	DailyDriving(ctx context.Context, tenantID string, vehicleIDs []string, from, to time.Time, timeZone string) ([]DailyDriving, error)
}

const (
	MaxDailyVehicles = 500
	MaxDailyDays     = 92
)

var ErrInvalidDailyRequest = errors.New("ask for 1 to 500 vehicles over 1 to 92 days")

// Daily covers today and the days-1 days before it, as calendar days in loc.
func (u *TripStatsUseCase) Daily(ctx context.Context, tenantID string, vehicleIDs []string, days int, loc *time.Location) ([]DailyDriving, error) {
	if len(vehicleIDs) == 0 || len(vehicleIDs) > MaxDailyVehicles || days < 1 || days > MaxDailyDays {
		return nil, ErrInvalidDailyRequest
	}
	store, ok := u.store.(DailyDrivingStore)
	if !ok {
		return []DailyDriving{}, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	now := u.clock.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day()-(days-1), 0, 0, 0, 0, loc)
	return store.DailyDriving(ctx, tenantID, vehicleIDs, start, now, loc.String())
}
