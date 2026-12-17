package application

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"
)

// TracePoint is one stored fix of a vehicle, with what the device said about itself then.
type TracePoint struct {
	At       time.Time
	Lat      float64
	Lng      float64
	SpeedKPH *float64
	Heading  *float64
	EngineOn *bool
}

type VehicleTraceStore interface {
	VehicleTrace(ctx context.Context, tenantID, vehicleID string, from, to time.Time, limit int) ([]TracePoint, error)
}

// Known is the newest reported value of one reading and when it was reported.
type Known[T any] struct {
	Value T
	At    time.Time
}

// VehicleLatestState is a vehicle's newest sample, fix or not, plus the newest value of
// each reading that only some packet types carry (GT06 status packets carry ignition,
// battery and signal; its GPS packets carry satellites).
type VehicleLatestState struct {
	Sample         TelemetrySample
	EngineOn       *Known[bool]
	ExternalPower  *Known[bool]
	BatteryLevel   *Known[float64]
	SignalStrength *Known[float64]
	PowerVoltage   *Known[float64]
	BatteryVoltage *Known[float64]
	Satellites     *Known[float64]
}

type VehicleStateStore interface {
	LatestStates(ctx context.Context, tenantID string, vehicleIDs []string, since, readingsSince time.Time) (map[string]VehicleLatestState, error)
}

type TracePathPoint struct {
	Lat      float64  `json:"lat"`
	Lng      float64  `json:"lng"`
	At       string   `json:"at"`
	SpeedKPH *float64 `json:"speed_kph,omitempty"`
}

type TraceStop struct {
	Lat     float64 `json:"lat"`
	Lng     float64 `json:"lng"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	Minutes float64 `json:"minutes"`
	// EngineOn is true when the engine ran through the stop (idling), false when off, nil when unknown.
	EngineOn *bool `json:"engine_on,omitempty"`
}

type TraceSummary struct {
	DistanceKM     float64  `json:"distance_km"`
	MaxSpeedKPH    *float64 `json:"max_speed_kph,omitempty"`
	AvgSpeedKPH    *float64 `json:"avg_speed_kph,omitempty"`
	MovingMinutes  float64  `json:"moving_minutes"`
	IdleMinutes    float64  `json:"idle_minutes"`
	StoppedMinutes float64  `json:"stopped_minutes"`
	Stops          int      `json:"stops"`
	Fixes          int      `json:"fixes"`
	FirstFixAt     string   `json:"first_fix_at,omitempty"`
	LastFixAt      string   `json:"last_fix_at,omitempty"`
}

type VehicleTrace struct {
	VehicleID string           `json:"vehicle_id"`
	From      string           `json:"from"`
	To        string           `json:"to"`
	Path      []TracePathPoint `json:"path"`
	Stops     []TraceStop      `json:"stops"`
	Summary   TraceSummary     `json:"summary"`
	// Truncated is true when the range held more fixes than are read at once; the trace covers the earliest ones.
	Truncated bool `json:"truncated"`
}

const (
	MaxTraceRange       = 31 * 24 * time.Hour
	maxTraceFixes       = 50000
	maxTracePathPoints  = 3000
	traceMovingKPH      = DrivingMovingKPH
	traceMaxHop         = DrivingMaxHop
	traceStopMinimum    = 5 * time.Minute
	traceStopRadiusM    = 80
	traceSimplifyStartM = 5
	// simplifyInputCap bounds the Douglas–Peucker input, whose worst case is quadratic.
	simplifyInputCap = 12000
)

// Hop rules shared with the daily driving figures (DailyDriving in the Timescale
// repository): a hop counts only when its fixes are at most DrivingMaxHop apart and
// it is not faster than DrivingJumpKPH (a GPS jump); a fix without a reported speed
// takes the hop's own speed; DrivingMovingKPH or faster is moving.
const (
	DrivingMaxHop    = 10 * time.Minute
	DrivingJumpKPH   = 200
	DrivingMovingKPH = 5
)

var ErrInvalidTraceRange = errors.New("from must be before to, at most 31 days apart")

type VehicleTraceUseCase struct {
	store    VehicleTraceStore
	state    VehicleStateStore
	playback VehiclePlaybackStore
	places   PlaceNameStore
	log      *slog.Logger
}

func NewVehicleTraceUseCase(store VehicleTraceStore, state VehicleStateStore) *VehicleTraceUseCase {
	return &VehicleTraceUseCase{store: store, state: state}
}

func (u *VehicleTraceUseCase) Trace(ctx context.Context, tenantID, vehicleID string, from, to time.Time) (VehicleTrace, error) {
	if !from.Before(to) || to.Sub(from) > MaxTraceRange {
		return VehicleTrace{}, ErrInvalidTraceRange
	}
	trace := VehicleTrace{VehicleID: vehicleID, From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339), Path: []TracePathPoint{}, Stops: []TraceStop{}}
	if u.store == nil || strings.TrimSpace(vehicleID) == "" {
		return trace, nil
	}
	points, err := u.store.VehicleTrace(ctx, tenantID, vehicleID, from, to, maxTraceFixes+1)
	if err != nil {
		return VehicleTrace{}, err
	}
	if len(points) > maxTraceFixes {
		points = points[:maxTraceFixes]
		trace.Truncated = true
	}
	BuildTrace(&trace, points)
	return trace, nil
}

func (u *VehicleTraceUseCase) LatestState(ctx context.Context, tenantID string, vehicleIDs []string, since, readingsSince time.Time) (map[string]VehicleLatestState, error) {
	if u.state == nil || len(vehicleIDs) == 0 {
		return map[string]VehicleLatestState{}, nil
	}
	return u.state.LatestStates(ctx, tenantID, vehicleIDs, since, readingsSince)
}

// BuildTrace turns raw fixes into a drawable path, the stops along it and the totals,
// using the hop rules above.
func BuildTrace(trace *VehicleTrace, points []TracePoint) {
	trace.Summary.Fixes = len(points)
	if len(points) == 0 {
		return
	}
	trace.Summary.FirstFixAt = points[0].At.UTC().Format(time.RFC3339)
	trace.Summary.LastFixAt = points[len(points)-1].At.UTC().Format(time.RFC3339)

	var maxSpeed float64
	var hasSpeed bool
	var movingKM float64
	for i, p := range points {
		if p.SpeedKPH != nil {
			hasSpeed = true
			maxSpeed = math.Max(maxSpeed, *p.SpeedKPH)
		}
		if i == 0 {
			continue
		}
		prev := points[i-1]
		gap := p.At.Sub(prev.At)
		if gap <= 0 || gap > traceMaxHop {
			continue
		}
		km := haversineKM(prev.Lat, prev.Lng, p.Lat, p.Lng)
		if km/gap.Hours() > DrivingJumpKPH {
			continue
		}
		minutes := gap.Minutes()
		if speedOf(p, km, gap) >= traceMovingKPH {
			trace.Summary.DistanceKM += km
			trace.Summary.MovingMinutes += minutes
			movingKM += km
		} else if p.EngineOn != nil && *p.EngineOn {
			trace.Summary.IdleMinutes += minutes
		}
	}
	if hasSpeed {
		trace.Summary.MaxSpeedKPH = roundPtr(maxSpeed)
	}
	if trace.Summary.MovingMinutes > 0 {
		trace.Summary.AvgSpeedKPH = roundPtr(movingKM / (trace.Summary.MovingMinutes / 60))
	}
	trace.Summary.DistanceKM = round1(trace.Summary.DistanceKM)
	trace.Summary.MovingMinutes = math.Round(trace.Summary.MovingMinutes)
	trace.Summary.IdleMinutes = math.Round(trace.Summary.IdleMinutes)

	trace.Stops = findStops(points)
	trace.Summary.Stops = len(trace.Stops)
	for _, stop := range trace.Stops {
		trace.Summary.StoppedMinutes += stop.Minutes
	}
	trace.Path = simplifyPath(withoutJumps(points))
}

// withoutJumps drops fixes that sit a GPS jump away from the last kept fix, so the
// drawn path has no spikes. A long silence before a far fix is a real move and stays.
func withoutJumps(points []TracePoint) []TracePoint {
	if len(points) < 2 {
		return points
	}
	kept := make([]TracePoint, 0, len(points))
	kept = append(kept, points[0])
	for _, p := range points[1:] {
		prev := kept[len(kept)-1]
		gap := p.At.Sub(prev.At)
		if gap > 0 && gap <= DrivingMaxHop && haversineKM(prev.Lat, prev.Lng, p.Lat, p.Lng)/gap.Hours() > DrivingJumpKPH {
			continue
		}
		kept = append(kept, p)
	}
	return kept
}

func speedOf(p TracePoint, km float64, gap time.Duration) float64 {
	if p.SpeedKPH != nil {
		return *p.SpeedKPH
	}
	return km / gap.Hours()
}

// findStops groups consecutive fixes that stay within a small radius for at least
// five minutes. A silence of more than five minutes between two nearby fixes is a
// stop too: most trackers report rarely, or not at all, while parked.
func findStops(points []TracePoint) []TraceStop {
	stops := []TraceStop{}
	start := 0
	for start < len(points) {
		if speedOrZero(points[start]) >= traceMovingKPH {
			start++
			continue
		}
		end := start
		for end+1 < len(points) &&
			haversineKM(points[start].Lat, points[start].Lng, points[end+1].Lat, points[end+1].Lng)*1000 <= traceStopRadiusM &&
			speedOrZero(points[end+1]) < traceMovingKPH {
			end++
		}
		first, last := points[start], points[end]
		if end+1 < len(points) && end == start {
			next := points[end+1]
			if next.At.Sub(last.At) >= traceStopMinimum && haversineKM(last.Lat, last.Lng, next.Lat, next.Lng)*1000 <= traceStopRadiusM*5 {
				last = TracePoint{At: next.At, Lat: last.Lat, Lng: last.Lng}
			}
		}
		if last.At.Sub(first.At) >= traceStopMinimum {
			stops = append(stops, TraceStop{
				Lat: first.Lat, Lng: first.Lng,
				From: first.At.UTC().Format(time.RFC3339), To: last.At.UTC().Format(time.RFC3339),
				Minutes:  math.Round(last.At.Sub(first.At).Minutes()),
				EngineOn: engineThrough(points[start : end+1]),
			})
		}
		start = end + 1
	}
	return stops
}

func speedOrZero(p TracePoint) float64 {
	if p.SpeedKPH == nil {
		return 0
	}
	return *p.SpeedKPH
}

func engineThrough(points []TracePoint) *bool {
	var seen, on bool
	for _, p := range points {
		if p.EngineOn == nil {
			continue
		}
		if !seen {
			seen, on = true, *p.EngineOn
		}
		on = on && *p.EngineOn
	}
	if !seen {
		return nil
	}
	return &on
}

// simplifyPath drops fixes that add nothing to the drawn line (Douglas–Peucker),
// widening the tolerance until the path fits the point budget. Long inputs are first
// thinned by distance, then evenly, so the simplification stays bounded.
func simplifyPath(points []TracePoint) []TracePathPoint {
	if len(points) == 0 {
		return []TracePathPoint{}
	}
	points = thin(points)
	keep := make([]bool, len(points))
	for tolerance := float64(traceSimplifyStartM); ; tolerance *= 2 {
		for i := range keep {
			keep[i] = false
		}
		douglasPeucker(points, 0, len(points)-1, tolerance, keep)
		count := 0
		for _, k := range keep {
			if k {
				count++
			}
		}
		if count <= maxTracePathPoints || tolerance > 5000 {
			break
		}
	}
	path := make([]TracePathPoint, 0, len(points))
	for i, p := range points {
		if keep[i] {
			path = append(path, TracePathPoint{Lat: p.Lat, Lng: p.Lng, At: p.At.UTC().Format(time.RFC3339), SpeedKPH: p.SpeedKPH})
		}
	}
	return path
}

func thin(points []TracePoint) []TracePoint {
	if len(points) <= simplifyInputCap {
		return points
	}
	near := make([]TracePoint, 0, len(points))
	near = append(near, points[0])
	for i := 1; i < len(points)-1; i++ {
		last := near[len(near)-1]
		if haversineKM(last.Lat, last.Lng, points[i].Lat, points[i].Lng)*1000 >= traceSimplifyStartM {
			near = append(near, points[i])
		}
	}
	near = append(near, points[len(points)-1])
	if len(near) <= simplifyInputCap {
		return near
	}
	step := float64(len(near)-1) / float64(simplifyInputCap-1)
	even := make([]TracePoint, 0, simplifyInputCap)
	for i := 0; i < simplifyInputCap; i++ {
		even = append(even, near[int(math.Round(float64(i)*step))])
	}
	return even
}

func douglasPeucker(points []TracePoint, first, last int, toleranceM float64, keep []bool) {
	keep[first], keep[last] = true, true
	stack := [][2]int{{first, last}}
	for len(stack) > 0 {
		span := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		a, b := span[0], span[1]
		if b-a < 2 {
			continue
		}
		farthest, distance := -1, 0.0
		for i := a + 1; i < b; i++ {
			d := offsetMeters(points[i], points[a], points[b])
			if d > distance {
				farthest, distance = i, d
			}
		}
		if farthest >= 0 && distance > toleranceM {
			keep[farthest] = true
			stack = append(stack, [2]int{a, farthest}, [2]int{farthest, b})
		}
	}
}

// offsetMeters is p's distance from the segment a–b on a local flat projection.
func offsetMeters(p, a, b TracePoint) float64 {
	const metersPerDegree = 111320.0
	cos := math.Cos(a.Lat * math.Pi / 180)
	ax, ay := 0.0, 0.0
	bx, by := (b.Lng-a.Lng)*metersPerDegree*cos, (b.Lat-a.Lat)*metersPerDegree
	px, py := (p.Lng-a.Lng)*metersPerDegree*cos, (p.Lat-a.Lat)*metersPerDegree
	dx, dy := bx-ax, by-ay
	length := dx*dx + dy*dy
	if length == 0 {
		return math.Hypot(px, py)
	}
	t := math.Max(0, math.Min(1, (px*dx+py*dy)/length))
	return math.Hypot(px-t*dx, py-t*dy)
}

func roundPtr(v float64) *float64 {
	r := round1(v)
	return &r
}
