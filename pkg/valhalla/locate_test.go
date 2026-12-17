package valhalla

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func named(distance float64, names ...string) LocateEdge {
	return LocateEdge{Distance: distance, EdgeInfo: LocateEdgeInfo{Names: names}}
}

func lagos() []LocateNode {
	return []LocateNode{{Administrative: &Administrative{Country: "Nigeria", State: "Lagos", ISO3166_2: "NG-LA"}}}
}

func noAdmins() []LocateNode {
	return []LocateNode{{Administrative: &Administrative{Country: "None", State: "None"}}}
}

func TestPlaceLabelPicking(t *testing.T) {
	cases := []struct {
		name string
		loc  Location
		want string
	}{
		{"named nearest edge", Location{Edges: []LocateEdge{named(30, "Allen Avenue"), named(4, "Acme Road")}, Nodes: lagos()}, "Acme Road, Lagos"},
		{"unnamed nearest edge falls back to the next", Location{Edges: []LocateEdge{named(2), named(9, " ", "Obafemi Awolowo Way")}, Nodes: lagos()}, "Obafemi Awolowo Way, Lagos"},
		{"no edges", Location{}, ""},
		{"no named edge gives the state", Location{Edges: []LocateEdge{named(3), named(8)}, Nodes: lagos()}, "Lagos"},
		{"street without a state", Location{Edges: []LocateEdge{named(3, "Acme Road")}}, "Acme Road"},
		{"tiles without admin data", Location{Edges: []LocateEdge{named(3, "Allen Avenue")}, Nodes: noAdmins()}, "Allen Avenue"},
		{"unnamed road without admin data", Location{Edges: []LocateEdge{named(3)}, Nodes: noAdmins()}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			street, _ := tc.loc.NearestStreet()
			if got := PlaceLabel(street, tc.loc.State()); got != tc.want {
				t.Errorf("label = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLocateSendsVerboseAutoLocations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/locate" {
			t.Errorf("path %s", r.URL.Path)
		}
		var body struct {
			Verbose   bool                 `json:"verbose"`
			Costing   string               `json:"costing"`
			Locations []map[string]float64 `json:"locations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.Verbose || body.Costing != "auto" || len(body.Locations) != 2 || body.Locations[0]["lat"] != 6.60276 || body.Locations[0]["lon"] != 3.35144 {
			t.Errorf("request %+v", body)
		}
		_, _ = w.Write([]byte(`[
			{"input_lat":6.60276,"input_lon":3.35144,"edges":[{"distance":4.2,"edge_info":{"names":["Acme Road"],"shape":"abc"}}],
			 "nodes":[{"administrative":{"iso_3166-1":"NG","country":"Nigeria","iso_3166-2":"NG-LA","state":"Lagos","time_zone_name":"Africa/Lagos"}}]},
			{"input_lat":0,"input_lon":0,"edges":null,"nodes":null,"reason":"No suitable edges near location"}]`))
	}))
	defer server.Close()

	got, err := NewClient(server.URL, nil).Locate(context.Background(), []LatLon{{6.60276, 3.35144}, {0, 0}})
	if err != nil {
		t.Fatalf("Locate: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d locations", len(got))
	}
	street, _ := got[0].NearestStreet()
	if street != "Acme Road" || got[0].State() != "Lagos" || got[0].Nodes[0].Administrative.TimeZone != "Africa/Lagos" {
		t.Errorf("first location %+v", got[0])
	}
	if street, edge := got[1].NearestStreet(); street != "" || edge != nil || got[1].State() != "" {
		t.Errorf("empty location read as %q/%v/%q", street, edge, got[1].State())
	}
}
