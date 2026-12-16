package application

import (
	"testing"
	"time"
)

func fix(at time.Time, lat, lng, speed float64, engine bool) TracePoint {
	return TracePoint{At: at, Lat: lat, Lng: lng, SpeedKPH: &speed, EngineOn: &engine}
}

func TestBuildTraceFindsStopsAndTotals(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	points := []TracePoint{
		fix(t0, 6.6000, 3.3500, 40, true),
		fix(t0.Add(time.Minute), 6.6090, 3.3500, 50, true),
		fix(t0.Add(2*time.Minute), 6.6180, 3.3500, 60, true),
		fix(t0.Add(3*time.Minute), 6.6181, 3.3501, 0, true),
		fix(t0.Add(6*time.Minute), 6.6181, 3.3501, 0, true),
		fix(t0.Add(10*time.Minute), 6.6182, 3.3501, 0, false),
		fix(t0.Add(11*time.Minute), 6.6270, 3.3501, 45, true),
	}
	trace := VehicleTrace{}
	BuildTrace(&trace, points)

	if len(trace.Stops) != 1 {
		t.Fatalf("want 1 stop, got %d: %+v", len(trace.Stops), trace.Stops)
	}
	if trace.Stops[0].Minutes != 7 {
		t.Fatalf("want a 7 minute stop, got %v", trace.Stops[0].Minutes)
	}
	if trace.Stops[0].EngineOn == nil || *trace.Stops[0].EngineOn {
		t.Fatalf("engine went off during the stop, want engine_on false")
	}
	if trace.Summary.MaxSpeedKPH == nil || *trace.Summary.MaxSpeedKPH != 60 {
		t.Fatalf("want max speed 60, got %v", trace.Summary.MaxSpeedKPH)
	}
	if trace.Summary.DistanceKM < 2.5 || trace.Summary.DistanceKM > 3.2 {
		t.Fatalf("want about 3 km moving, got %v", trace.Summary.DistanceKM)
	}
	if trace.Summary.IdleMinutes != 4 {
		t.Fatalf("want 4 idle minutes with the engine on, got %v", trace.Summary.IdleMinutes)
	}
	if len(trace.Path) < 2 || trace.Path[0].At != t0.Format(time.RFC3339) {
		t.Fatalf("path must start at the first fix: %+v", trace.Path)
	}
}

func TestBuildTraceSkipsGPSJumpsAndLongGaps(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	points := []TracePoint{
		fix(t0, 6.60, 3.35, 30, true),
		fix(t0.Add(time.Minute), 9.00, 7.40, 30, true),
		fix(t0.Add(2*time.Hour), 9.01, 7.40, 30, true),
	}
	trace := VehicleTrace{}
	BuildTrace(&trace, points)
	if trace.Summary.DistanceKM != 0 {
		t.Fatalf("jumps and gaps must not add distance, got %v", trace.Summary.DistanceKM)
	}
}

func TestSimplifyPathDropsStraightLineFixes(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	points := []TracePoint{}
	for i := 0; i < 100; i++ {
		points = append(points, fix(t0.Add(time.Duration(i)*time.Second), 6.6+float64(i)*0.0001, 3.35, 30, true))
	}
	if path := simplifyPath(points); len(path) != 2 {
		t.Fatalf("a straight line needs only its ends, got %d points", len(path))
	}
}
