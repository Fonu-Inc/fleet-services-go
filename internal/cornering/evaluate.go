package cornering

import (
	"math"
	"time"

	"github.com/truckmoov/services-go/pkg/valhalla"
)

type Method string

const (
	MethodCurve      Method = "curve"
	MethodJunction   Method = "junction"
	MethodRoundabout Method = "roundabout"
)

type DetectConfig struct {
	MinLateralG   float64
	MinConfidence float64
	// Nominal radii for a turn at a junction, where the map has a corner rather than a drawn curve.
	JunctionTightRadiusM float64
	JunctionRadiusM      float64
	MinCurveRadiusM      float64
	MinArcM              float64
	// Below this the road itself barely turns, so the GPS course change was noise.
	MinRoadTurnDeg float64
}

type Detection struct {
	TenantID     string
	VehicleID    string
	DeviceID     string
	SourceEvent  string
	At           time.Time
	Lat          float64
	Lon          float64
	SpeedKPH     float64
	LateralG     float64
	RadiusM      float64
	TurnDeg      float64
	Method       Method
	Confidence   float64
	RoadClass    string
	RoadName     string
	WayID        int64
	WindowStart  time.Time
	WindowEnd    time.Time
	ReceivedAt   time.Time
	MatchedFixes int
}

// Outcome says why a turn did or did not become a detection; it labels the metrics.
type Outcome string

const (
	OutcomeDetected       Outcome = "detected"
	OutcomeBelowThreshold Outcome = "below_threshold"
	OutcomeLowConfidence  Outcome = "low_confidence"
	OutcomeNoRoadTurn     Outcome = "no_road_turn"
	OutcomeUnmatched      Outcome = "unmatched"
	OutcomeTooSlow        Outcome = "too_slow"
)

var minorRoads = map[string]bool{
	"tertiary": true, "unclassified": true, "residential": true, "service_other": true, "service": true,
}

type matchedFix struct {
	fix      Fix
	distance float64
	offsetM  float64
	edge     int
	kind     string
}

// Evaluate sizes a candidate turn on the matched road. It never guesses: anything it cannot place on
// the map comes back without a detection.
func Evaluate(req TurnRequest, trace valhalla.TurnTrace, cfg DetectConfig, minSpeedKPH float64) (Detection, Outcome) {
	shape, err := valhalla.DecodePolyline6(trace.Shape)
	if err != nil || len(shape) < 2 || len(trace.Edges) == 0 || len(trace.MatchedPoints) != len(req.Fixes) {
		return Detection{}, OutcomeUnmatched
	}
	raw := make([]point, len(shape))
	for i, s := range shape {
		raw[i] = point{Lat: s.Lat, Lon: s.Lon}
	}
	road := newPath(raw)
	if len(road.head) < 1 {
		return Detection{}, OutcomeUnmatched
	}

	first := max(0, req.Trigger-2)
	last := len(req.Fixes) - 1
	matched := make([]matchedFix, 0, last-first+1)
	for i := first; i <= last; i++ {
		mp := trace.MatchedPoints[i]
		if mp.Type == "unmatched" || mp.EdgeIndex == nil || *mp.EdgeIndex < 0 || *mp.EdgeIndex >= len(trace.Edges) {
			return Detection{}, OutcomeUnmatched
		}
		edge := trace.Edges[*mp.EdgeIndex]
		begin := road.cum[road.vertexAt(edge.BeginShapeIndex)]
		end := road.cum[road.vertexAt(edge.EndShapeIndex)]
		matched = append(matched, matchedFix{
			fix:      req.Fixes[i],
			distance: begin + mp.DistanceAlongEdge*(end-begin),
			offsetM:  mp.DistanceFromTracePoint,
			edge:     *mp.EdgeIndex,
			kind:     mp.Type,
		})
	}
	from, to := matched[0].distance, matched[len(matched)-1].distance
	if to-from < 1 {
		return Detection{}, OutcomeNoRoadTurn
	}
	roadTurn, ok := road.headingChange(from, to)
	if !ok || math.Abs(roadTurn) < cfg.MinRoadTurnDeg {
		return Detection{}, OutcomeNoRoadTurn
	}

	speed, ok := apexSpeed(matched, req.Trigger-first)
	if !ok || speed < minSpeedKPH {
		return Detection{}, OutcomeTooSlow
	}

	firstEdge, lastEdge := matched[0].edge, matched[len(matched)-1].edge
	d := Detection{TurnDeg: math.Abs(roadTurn), SpeedKPH: speed}
	confidence := 0.0
	if r, center, ok := roundaboutRadius(trace, road, firstEdge, lastEdge); ok {
		d.Method, d.RadiusM = MethodRoundabout, r
		d.Lat, d.Lon = center.Lat, center.Lon
		confidence = 0.75
	} else if turn, node, tight, ok := junctionTurn(trace, road, firstEdge, lastEdge); ok && turn >= cfg.MinRoadTurnDeg && turn >= 0.5*math.Abs(roadTurn) {
		d.Method, d.RadiusM = MethodJunction, cfg.JunctionRadiusM
		if tight {
			d.RadiusM = cfg.JunctionTightRadiusM
		}
		d.Lat, d.Lon = node.Lat, node.Lon
		confidence = 0.55
	} else if r, apex, segments, ok := road.tightestArc(from, to, cfg.MinArcM); ok {
		d.Method, d.RadiusM = MethodCurve, math.Max(r, cfg.MinCurveRadiusM)
		d.Lat, d.Lon = apex.Lat, apex.Lon
		confidence = 0.85
		if segments < 3 {
			confidence *= 0.8
		}
	} else {
		return Detection{}, OutcomeNoRoadTurn
	}

	d.LateralG = lateralG(speed, d.RadiusM)
	confidence *= matchQuality(matched)
	// Trucks roll over well before 1 g; a reading past it means the match or the speed is wrong.
	if d.LateralG > 1.0 {
		confidence *= 0.3
	}
	d.Confidence = math.Round(confidence*100) / 100

	apexEdge := trace.Edges[matched[min(req.Trigger-first, len(matched)-1)].edge]
	d.RoadClass, d.WayID = apexEdge.RoadClass, apexEdge.WayID
	if len(apexEdge.Names) > 0 {
		d.RoadName = apexEdge.Names[0]
	}
	trig := req.Fixes[req.Trigger]
	d.TenantID, d.VehicleID, d.DeviceID, d.SourceEvent = trig.TenantID, trig.VehicleID, trig.DeviceID, trig.EventID
	d.At, d.ReceivedAt = trig.Time, trig.ReceivedAt
	d.WindowStart, d.WindowEnd = req.Fixes[first].Time, req.Fixes[last].Time
	d.MatchedFixes = len(matched)

	if d.LateralG < cfg.MinLateralG {
		return d, OutcomeBelowThreshold
	}
	if d.Confidence < cfg.MinConfidence {
		return d, OutcomeLowConfidence
	}
	return d, OutcomeDetected
}

// apexSpeed is the lowest speed through the turn: drivers brake into a corner and power out, so the
// slowest fix around it is the closest the 5 s reports get to the apex.
func apexSpeed(matched []matchedFix, trigger int) (float64, bool) {
	lo := max(0, trigger-1)
	speed := math.Inf(1)
	for _, m := range matched[lo:] {
		if m.fix.HasSpeed {
			speed = math.Min(speed, m.fix.SpeedKPH)
		}
	}
	if math.IsInf(speed, 1) {
		return 0, false
	}
	return speed, true
}

func matchQuality(matched []matchedFix) float64 {
	q := 1.0
	var offset float64
	var maxGap time.Duration
	for i, m := range matched {
		offset += m.offsetM
		if m.kind == "interpolated" {
			q *= 0.9
		}
		if i > 0 {
			maxGap = max(maxGap, m.fix.Time.Sub(matched[i-1].fix.Time))
		}
	}
	switch mean := offset / float64(len(matched)); {
	case mean > 20:
		q *= 0.5
	case mean > 10:
		q *= 0.8
	}
	if maxGap > 8*time.Second {
		q *= 0.8
	}
	return q
}

const (
	minRoundaboutRadiusM = 5
	maxRoundaboutRadiusM = 80
)

// roundaboutRadius fits a circle to the ring the vehicle drove on, taking the whole run of roundabout
// edges around the turn so the fit sees as much of the ring as the match has.
func roundaboutRadius(trace valhalla.TurnTrace, road path, firstEdge, lastEdge int) (float64, point, bool) {
	start, end := -1, -1
	for e := firstEdge; e <= lastEdge; e++ {
		if trace.Edges[e].Roundabout {
			if start < 0 {
				start = e
			}
			end = e
		}
	}
	if start < 0 {
		return 0, point{}, false
	}
	for start > 0 && trace.Edges[start-1].Roundabout {
		start--
	}
	for end+1 < len(trace.Edges) && trace.Edges[end+1].Roundabout {
		end++
	}
	var ring []point
	for v := road.vertexAt(trace.Edges[start].BeginShapeIndex); v <= road.vertexAt(trace.Edges[end].EndShapeIndex) && v < len(road.pts); v++ {
		ring = append(ring, road.pts[v])
	}
	if len(ring) < 4 {
		return 0, point{}, false
	}
	center, r, ok := fitCircle(ring)
	if !ok || r < minRoundaboutRadiusM || r > maxRoundaboutRadiusM {
		return 0, point{}, false
	}
	return r, center, true
}

// junctionTurn is the sharpest turn taken at an intersection node between the edges driven, with
// internal-intersection edges (the short links inside a dual-carriageway junction) folded into it.
func junctionTurn(trace valhalla.TurnTrace, road path, firstEdge, lastEdge int) (turn float64, node point, tight bool, ok bool) {
	for e := firstEdge; e < lastEdge; e++ {
		in := trace.Edges[e]
		if in.InternalIntersection {
			continue
		}
		out := e + 1
		intersection := hasIntersectingEdges(in.EndNode)
		for out < lastEdge && trace.Edges[out].InternalIntersection {
			intersection = true
			out++
		}
		next := trace.Edges[out]
		if next.InternalIntersection {
			intersection = true
		}
		if !intersection {
			continue
		}
		t := absTurnDeg(in.EndHeading, next.BeginHeading)
		if t > turn {
			turn = t
			node = road.pts[min(road.vertexAt(in.EndShapeIndex), len(road.pts)-1)]
			tight = t >= 60 && minorRoads[in.RoadClass] && minorRoads[next.RoadClass]
			ok = true
		}
	}
	return turn, node, tight, ok
}

func hasIntersectingEdges(n *valhalla.TurnNode) bool {
	return n != nil && len(n.IntersectingEdges) > 0
}
