package cornering

import (
	"math"
	"time"

	"github.com/truckmoov/services-go/pkg/valhalla"
)

var origin = point{Lat: 6.5244, Lon: 3.3792}

// offset moves p by east/north metres.
func offset(p point, eastM, northM float64) point {
	return point{
		Lat: p.Lat + degrees(northM/earthRadiusM),
		Lon: p.Lon + degrees(eastM/(earthRadiusM*math.Cos(radians(p.Lat)))),
	}
}

// arc samples a circle of radius r around center from one compass angle to another (degrees, clockwise from north).
func arc(center point, r, fromDeg, toDeg float64, n int) []point {
	pts := make([]point, n)
	for i := range n {
		a := radians(fromDeg + (toDeg-fromDeg)*float64(i)/float64(n-1))
		pts[i] = offset(center, r*math.Sin(a), r*math.Cos(a))
	}
	return pts
}

func toLatLon(pts []point) []valhalla.LatLon {
	out := make([]valhalla.LatLon, len(pts))
	for i, p := range pts {
		out[i] = valhalla.LatLon{Lat: p.Lat, Lon: p.Lon}
	}
	return out
}

var t0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

func fixAt(i int, p point, kph float64) Fix {
	return Fix{
		TenantID: "t1", VehicleID: "v1", EventID: "e", Time: t0.Add(time.Duration(i) * 5 * time.Second),
		Lat: p.Lat, Lon: p.Lon, SpeedKPH: kph, HasSpeed: true, ReceivedAt: t0,
	}
}

func intp(i int) *int { return &i }

// edgeSpec describes one matched edge as a run of shape vertices.
type edgeSpec struct {
	from, to     int
	roadClass    string
	roundabout   bool
	internal     bool
	intersecting int
}

// traceFor builds a Valhalla answer: the road shape, its edges, and each fix snapped to the
// nearest shape vertex.
func traceFor(shape []point, edges []edgeSpec, fixes []Fix) valhalla.TurnTrace {
	road := newPath(shape)
	tt := valhalla.TurnTrace{Shape: valhalla.EncodePolyline6(toLatLon(shape))}
	for _, e := range edges {
		begin, _ := road.segmentHeadingAt(e.from)
		end, _ := road.segmentHeadingAt(e.to - 1)
		var node *valhalla.TurnNode
		if e.intersecting > 0 {
			node = &valhalla.TurnNode{Type: "street_intersection", IntersectingEdges: make([]valhalla.IntersectingEdge, e.intersecting)}
		}
		tt.Edges = append(tt.Edges, valhalla.TurnEdge{
			RoadClass: e.roadClass, BeginShapeIndex: e.from, EndShapeIndex: e.to,
			BeginHeading: begin, EndHeading: end, Roundabout: e.roundabout, InternalIntersection: e.internal,
			EndNode: node, WayID: 42, Names: []string{"Test Road"},
		})
	}
	for _, f := range fixes {
		best, bestD := 0, math.Inf(1)
		for i, s := range shape {
			if d := distanceM(s, f.point()); d < bestD {
				best, bestD = i, d
			}
		}
		edge := 0
		for k, e := range edges {
			if best >= e.from && best <= e.to {
				edge = k
				if best < e.to {
					break
				}
			}
		}
		e := edges[edge]
		along := 0.0
		if span := road.cum[e.to] - road.cum[e.from]; span > 0 {
			along = (road.cum[best] - road.cum[e.from]) / span
		}
		tt.MatchedPoints = append(tt.MatchedPoints, valhalla.TurnMatchedPoint{
			Lat: shape[best].Lat, Lon: shape[best].Lon, Type: "matched", EdgeIndex: intp(edge),
			DistanceAlongEdge: along, DistanceFromTracePoint: bestD,
		})
	}
	return tt
}

func (p path) segmentHeadingAt(v int) (float64, bool) {
	if v < 0 || v >= len(p.head) {
		if len(p.head) == 0 {
			return 0, false
		}
		return p.head[len(p.head)-1], true
	}
	return p.head[v], true
}

var testDetect = DetectConfig{
	MinLateralG: 0.3, MinConfidence: 0.4, JunctionTightRadiusM: 12, JunctionRadiusM: 20,
	MinCurveRadiusM: 8, MinArcM: 15, MinRoadTurnDeg: 20,
}

var testTrigger = TriggerConfig{WindowSize: 8, MinTurnDeg: 25, MinSpeedKPH: 15, MaxExtensions: 3, MaxGap: 30 * time.Second}
