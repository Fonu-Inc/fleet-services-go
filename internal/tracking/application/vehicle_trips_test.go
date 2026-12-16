package application

import (
	"testing"
	"time"
)

func TestFindTrips_SplitsOnLongStopAndMarksActive(t *testing.T) {
	start := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	fix := func(min int, lat float64, kph float64) TracePoint {
		s := kph
		return TracePoint{At: start.Add(time.Duration(min) * time.Minute), Lat: lat, Lng: 3.35, SpeedKPH: &s}
	}
	points := []TracePoint{
		fix(0, 6.600, 0), fix(1, 6.605, 30), fix(2, 6.610, 30), fix(3, 6.610, 0),
		fix(40, 6.610, 0), fix(41, 6.615, 30), fix(42, 6.620, 30),
	}
	trips := FindTrips("v1", points, start.Add(45*time.Minute))
	if len(trips) != 2 {
		t.Fatalf("want 2 trips, got %d", len(trips))
	}
	if trips[0].Status != "completed" || trips[1].Status != "active" {
		t.Fatalf("statuses %q %q", trips[0].Status, trips[1].Status)
	}
	if trips[0].StartedAt != "2026-12-15T08:00:00Z" || trips[0].EndedAt != "2026-12-15T08:03:00Z" {
		t.Fatalf("first trip %s → %s", trips[0].StartedAt, trips[0].EndedAt)
	}
	if trips[0].DistanceKM < 1 || trips[0].DistanceKM > 1.2 {
		t.Fatalf("first trip distance %v", trips[0].DistanceKM)
	}
}
