package valhalla

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
)

// Curvature is absent on builds that do not export it; anything non-numeric reads as unknown.
type Curvature struct {
	Value float64
	Known bool
}

func (c *Curvature) UnmarshalJSON(raw []byte) error {
	var v float64
	if json.Unmarshal(raw, &v) == nil {
		*c = Curvature{Value: v, Known: true}
	}
	return nil
}

type IntersectingEdge struct {
	BeginHeading float64 `json:"begin_heading"`
	RoadClass    string  `json:"road_class"`
}

type TurnNode struct {
	Type              string             `json:"type"`
	IntersectingEdges []IntersectingEdge `json:"intersecting_edges"`
}

type TurnEdge struct {
	Names                []string  `json:"names"`
	RoadClass            string    `json:"road_class"`
	WayID                int64     `json:"way_id"`
	LengthKM             float64   `json:"length"`
	BeginHeading         float64   `json:"begin_heading"`
	EndHeading           float64   `json:"end_heading"`
	BeginShapeIndex      int       `json:"begin_shape_index"`
	EndShapeIndex        int       `json:"end_shape_index"`
	Roundabout           bool      `json:"roundabout"`
	InternalIntersection bool      `json:"internal_intersection"`
	Curvature            Curvature `json:"curvature"`
	EndNode              *TurnNode `json:"end_node"`
}

type TurnMatchedPoint struct {
	Lat                    float64 `json:"lat"`
	Lon                    float64 `json:"lon"`
	Type                   string  `json:"type"`
	EdgeIndex              *int    `json:"edge_index"`
	DistanceAlongEdge      float64 `json:"distance_along_edge"`
	DistanceFromTracePoint float64 `json:"distance_from_trace_point"`
}

type TurnTrace struct {
	// Encoded polyline, precision 6.
	Shape         string             `json:"shape"`
	Edges         []TurnEdge         `json:"edges"`
	MatchedPoints []TurnMatchedPoint `json:"matched_points"`
}

var turnFilters = map[string]any{
	"action": "include",
	"attributes": []string{
		"shape",
		"edge.names", "edge.road_class", "edge.way_id", "edge.length",
		"edge.begin_heading", "edge.end_heading", "edge.begin_shape_index", "edge.end_shape_index",
		"edge.roundabout", "edge.internal_intersection", "edge.curvature",
		"node.type", "node.intersecting_edge.begin_heading", "node.intersecting_edge.road_class",
		"matched.point", "matched.type", "matched.edge_index",
		"matched.distance_along_edge", "matched.distance_from_trace_point",
	},
}

// TraceTurn map-matches a short window of fixes with the geometry needed to size a turn.
func (c *Client) TraceTurn(ctx context.Context, trace []TracePoint) (TurnTrace, error) {
	var result TurnTrace
	err := c.traceAttributes(ctx, map[string]any{
		"shape":       trace,
		"costing":     "truck",
		"shape_match": "map_snap",
		"filters":     turnFilters,
	}, &result)
	return result, err
}

type LatLon struct {
	Lat float64
	Lon float64
}

func DecodePolyline6(encoded string) ([]LatLon, error) {
	points := make([]LatLon, 0, len(encoded)/4)
	var lat, lon int64
	for i := 0; i < len(encoded); {
		for axis := 0; axis < 2; axis++ {
			var result int64
			var shift uint
			for {
				if i >= len(encoded) {
					return nil, fmt.Errorf("polyline truncated at byte %d", i)
				}
				b := int64(encoded[i]) - 63
				i++
				result |= (b & 0x1f) << shift
				shift += 5
				if b < 0x20 {
					break
				}
				if shift > 60 {
					return nil, fmt.Errorf("polyline value overflows at byte %d", i)
				}
			}
			delta := result >> 1
			if result&1 != 0 {
				delta = ^delta
			}
			if axis == 0 {
				lat += delta
			} else {
				lon += delta
			}
		}
		points = append(points, LatLon{Lat: float64(lat) / 1e6, Lon: float64(lon) / 1e6})
	}
	return points, nil
}

func EncodePolyline6(points []LatLon) string {
	out := make([]byte, 0, len(points)*8)
	var prevLat, prevLon int64
	for _, p := range points {
		lat := int64(math.Round(p.Lat * 1e6))
		lon := int64(math.Round(p.Lon * 1e6))
		out = appendPolylineValue(out, lat-prevLat)
		out = appendPolylineValue(out, lon-prevLon)
		prevLat, prevLon = lat, lon
	}
	return string(out)
}

func appendPolylineValue(out []byte, v int64) []byte {
	u := v << 1
	if v < 0 {
		u = ^u
	}
	for u >= 0x20 {
		out = append(out, byte((0x20|(u&0x1f))+63))
		u >>= 5
	}
	return append(out, byte(u+63))
}
