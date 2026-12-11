package application

import (
	"context"
	"errors"
	"time"
)

// DailyDriving is one vehicle's driving on one Lagos calendar day.
type DailyDriving struct {
	VehicleID      string  `json:"vehicle_id"`
	Date           string  `json:"date"`
	DistanceKM     float64 `json:"distance_km"`
	DrivingMinutes float64 `json:"driving_minutes"`
	IdleMinutes    float64 `json:"idle_minutes"`
	Trips          int     `json:"trips"`
	NightTrips     int     `json:"night_trips"`
}

// DailyDrivingStore sums recorded positions into per-day driving.
type DailyDrivingStore interface {
	DailyDriving(ctx context.Context, tenantID string, vehicleIDs []string, from, to time.Time) ([]DailyDriving, error)
}

const (
	MaxDailyVehicles = 500
	MaxDailyDays     = 92
)

var ErrInvalidDailyRequest = errors.New("ask for 1 to 500 vehicles over 1 to 92 days")

// Daily reads the last `days` days of driving for the vehicles, today included.
func (u *TripStatsUseCase) Daily(ctx context.Context, tenantID string, vehicleIDs []string, days int) ([]DailyDriving, error) {
	if len(vehicleIDs) == 0 || len(vehicleIDs) > MaxDailyVehicles || days < 1 || days > MaxDailyDays {
		return nil, ErrInvalidDailyRequest
	}
	store, ok := u.store.(DailyDrivingStore)
	if !ok {
		return []DailyDriving{}, nil
	}
	now := u.clock.Now()
	return store.DailyDriving(ctx, tenantID, vehicleIDs, now.Add(-time.Duration(days)*24*time.Hour), now)
}
