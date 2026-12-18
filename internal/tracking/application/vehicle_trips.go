package application

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
)

type TripPlace struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
	// Place is the nearest named street and state, once looked up.
	Place *string `json:"place,omitempty"`
}

// VehicleTrip is one journey worked out from a vehicle's fixes, with the same
// rules as the daily driving trip count: it starts at a moving fix with no moving
// fix in the TripBreak before it, and ends at the last moving fix before such a break.
type VehicleTrip struct {
	VehicleID       string    `json:"vehicle_id"`
	Status          string    `json:"status"`
	StartedAt       string    `json:"started_at"`
	EndedAt         string    `json:"ended_at"`
	Start           TripPlace `json:"start"`
	End             TripPlace `json:"end"`
	DistanceKM      float64   `json:"distance_km"`
	DurationMinutes float64   `json:"duration_minutes"`
	MaxSpeedKPH     *float64  `json:"max_speed_kph,omitempty"`
	AvgSpeedKPH     *float64  `json:"avg_speed_kph,omitempty"`
}

type VehicleTrips struct {
	From  string        `json:"from"`
	To    string        `json:"to"`
	Trips []VehicleTrip `json:"trips"`
	// Truncated lists vehicles whose range held more fixes than are read at once; their trips cover the earliest ones.
	Truncated []string `json:"truncated"`
}

const (
	TripBreak       = 10 * time.Minute
	MaxTripVehicles = 50
	MinTripKM       = 0.2
)

var ErrInvalidTripsRequest = errors.New("ask for 1 to 50 vehicles, from before to, at most 31 days apart")

func (u *VehicleTraceUseCase) Trips(ctx context.Context, tenantID string, vehicleIDs []string, from, to, now time.Time) (VehicleTrips, error) {
	if len(vehicleIDs) == 0 || len(vehicleIDs) > MaxTripVehicles || !from.Before(to) || to.Sub(from) > MaxTraceRange {
		return VehicleTrips{}, ErrInvalidTripsRequest
	}
	out := VehicleTrips{From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339), Trips: []VehicleTrip{}, Truncated: []string{}}
	if u.store == nil {
		return out, nil
	}
	for _, vehicleID := range vehicleIDs {
		if strings.TrimSpace(vehicleID) == "" {
			continue
		}
		points, err := u.store.VehicleTrace(ctx, tenantID, vehicleID, from, to, maxTraceFixes+1)
		if err != nil {
			return VehicleTrips{}, err
		}
		if len(points) > maxTraceFixes {
			points = points[:maxTraceFixes]
			out.Truncated = append(out.Truncated, vehicleID)
		}
		out.Trips = append(out.Trips, FindTrips(vehicleID, points, now)...)
	}
	u.namePlaces(ctx, out.Trips)
	return out, nil
}

// FindTrips splits fixes into trips. A trip runs from the fix it set off from to the
// fix it came to rest at; hops that are too long or GPS jumps add no distance.
// The last trip is active when its last moving fix is within TripBreak of now.
func FindTrips(vehicleID string, points []TracePoint, now time.Time) []VehicleTrip {
	trips := []VehicleTrip{}
	var cur *VehicleTrip
	var lastMove time.Time
	var movingKM, movingHours, maxSpeed float64
	var hasSpeed bool
	finish := func() {
		if cur == nil {
			return
		}
		if cur.DistanceKM >= MinTripKM {
			cur.DistanceKM = round1(cur.DistanceKM)
			started, _ := time.Parse(time.RFC3339, cur.StartedAt)
			ended, _ := time.Parse(time.RFC3339, cur.EndedAt)
			cur.DurationMinutes = math.Round(ended.Sub(started).Minutes())
			if hasSpeed {
				cur.MaxSpeedKPH = roundPtr(maxSpeed)
			}
			if movingHours > 0 {
				cur.AvgSpeedKPH = roundPtr(movingKM / movingHours)
			}
			trips = append(trips, *cur)
		}
		cur, movingKM, movingHours, maxSpeed, hasSpeed = nil, 0, 0, 0, false
	}
	for i := 1; i < len(points); i++ {
		prev, p := points[i-1], points[i]
		gap := p.At.Sub(prev.At)
		if gap <= 0 {
			continue
		}
		km := haversineKM(prev.Lat, prev.Lng, p.Lat, p.Lng)
		counted := gap <= DrivingMaxHop && km/gap.Hours() <= DrivingJumpKPH
		if !counted || speedOf(p, km, gap) < DrivingMovingKPH {
			if cur != nil && counted && p.At.Sub(lastMove) <= TripBreak && cur.End == (TripPlace{Lat: prev.Lat, Lng: prev.Lng}) {
				cur.End = TripPlace{Lat: p.Lat, Lng: p.Lng}
				cur.EndedAt = p.At.UTC().Format(time.RFC3339)
			}
			continue
		}
		if cur != nil && p.At.Sub(lastMove) > TripBreak {
			finish()
		}
		if cur == nil {
			cur = &VehicleTrip{
				VehicleID: vehicleID, Status: "completed",
				StartedAt: prev.At.UTC().Format(time.RFC3339), Start: TripPlace{Lat: prev.Lat, Lng: prev.Lng},
			}
		}
		cur.DistanceKM += km
		movingKM += km
		movingHours += gap.Hours()
		if p.SpeedKPH != nil {
			hasSpeed = true
			maxSpeed = math.Max(maxSpeed, *p.SpeedKPH)
		}
		cur.End = TripPlace{Lat: p.Lat, Lng: p.Lng}
		cur.EndedAt = p.At.UTC().Format(time.RFC3339)
		lastMove = p.At
	}
	active := cur != nil && now.Sub(lastMove) <= TripBreak
	before := len(trips)
	finish()
	if active && len(trips) > before {
		trips[len(trips)-1].Status = "active"
	}
	return trips
}
