package valhalla

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTraceTurnAsksForGeometryAndReadsIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ShapeMatch string `json:"shape_match"`
			Filters    struct {
				Attributes []string `json:"attributes"`
			} `json:"filters"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		want := map[string]bool{"shape": false, "edge.begin_heading": false, "edge.roundabout": false, "matched.distance_along_edge": false}
		for _, a := range body.Filters.Attributes {
			if _, ok := want[a]; ok {
				want[a] = true
			}
		}
		for a, seen := range want {
			if !seen {
				t.Errorf("filter %s not requested", a)
			}
		}
		if body.ShapeMatch != "map_snap" {
			t.Errorf("shape_match %q", body.ShapeMatch)
		}
		_, _ = w.Write([]byte(`{"shape":"` + EncodePolyline6([]LatLon{{6.5, 3.3}, {6.5001, 3.3}}) + `",
			"edges":[{"road_class":"primary","begin_heading":0,"end_heading":2,"begin_shape_index":0,"end_shape_index":1,"roundabout":true,"curvature":"n/a",
			"end_node":{"type":"street_intersection","intersecting_edges":[{"begin_heading":90}]}}],
			"matched_points":[{"lat":6.5,"lon":3.3,"type":"matched","edge_index":0,"distance_along_edge":0.25}]}`))
	}))
	defer server.Close()

	got, err := NewClient(server.URL, server.Client()).TraceTurn(context.Background(), []TracePoint{{Lat: 6.5, Lon: 3.3}})
	if err != nil {
		t.Fatal(err)
	}
	e := got.Edges[0]
	if !e.Roundabout || e.EndHeading != 2 || e.EndNode == nil || len(e.EndNode.IntersectingEdges) != 1 || e.Curvature.Known {
		t.Fatalf("edge %+v", e)
	}
	if got.MatchedPoints[0].DistanceAlongEdge != 0.25 {
		t.Fatalf("matched %+v", got.MatchedPoints[0])
	}
	pts, err := DecodePolyline6(got.Shape)
	if err != nil || len(pts) != 2 {
		t.Fatalf("shape %v %v", pts, err)
	}
}

func TestTraceTurnReadsARefusalAsNoMatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error_code":171,"error":"No suitable edges near location"}`, http.StatusBadRequest)
	}))
	defer server.Close()
	_, err := NewClient(server.URL, server.Client()).TraceTurn(context.Background(), []TracePoint{{Lat: 0, Lon: 0}})
	if !errors.Is(err, ErrNoMatch) {
		t.Fatalf("want ErrNoMatch, got %v", err)
	}
}
