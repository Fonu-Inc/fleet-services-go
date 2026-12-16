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

func TestBuildTraceDrawsNoGPSJumpSpikes(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	points := []TracePoint{
		fix(t0, 6.600, 3.350, 30, true),
		fix(t0.Add(time.Minute), 6.605, 3.350, 30, true),
		fix(t0.Add(2*time.Minute), 9.000, 7.400, 30, true),
		fix(t0.Add(3*time.Minute), 6.615, 3.350, 30, true),
	}
	trace := VehicleTrace{}
	BuildTrace(&trace, points)
	for _, p := range trace.Path {
		if p.Lat == 9.000 {
			t.Fatalf("the jump fix must not be drawn: %+v", trace.Path)
		}
	}
}

func TestSimplifyPathBoundsLongInput(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	points := make([]TracePoint, 0, 50000)
	for i := 0; i < 50000; i++ {
		lat := 6.6 + float64(i)*0.0002
		lng := 3.35 + 0.001*float64(i%2)
		points = append(points, fix(t0.Add(time.Duration(i)*time.Second), lat, lng, 40, true))
	}
	path := simplifyPath(points)
	if len(path) > maxTracePathPoints || path[0].At != points[0].At.Format(time.RFC3339) || path[len(path)-1].At != points[len(points)-1].At.Format(time.RFC3339) {
		t.Fatalf("want at most %d points keeping both ends, got %d", maxTracePathPoints, len(path))
	}
}

func TestTraceSpeedlessFixTakesTheHopSpeed(t *testing.T) {
	t0 := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	p0 := TracePoint{At: t0, Lat: 6.60, Lng: 3.35}
	p1 := TracePoint{At: t0.Add(time.Minute), Lat: 6.605, Lng: 3.35}
	trace := VehicleTrace{}
	BuildTrace(&trace, []TracePoint{p0, p1})
	if trace.Summary.DistanceKM == 0 || trace.Summary.MovingMinutes != 1 {
		t.Fatalf("a hop of about 33 km/h without reported speed is moving, got %+v", trace.Summary)
	}
}
