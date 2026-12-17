package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

func TestPlaceLabelsLocatesTheStreetEndForTheState(t *testing.T) {
	end := valhalla.EncodePolyline6([]valhalla.LatLon{{Lat: 6.6031, Lon: 3.3519}, {Lat: 6.6040, Lon: 3.3520}})
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Locations []struct{ Lat, Lon float64 } `json:"locations"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch calls {
		case 1:
			if len(body.Locations) != 3 {
				t.Errorf("first call sent %d locations", len(body.Locations))
			}
			_, _ = fmt.Fprintf(w, `[
				{"edges":[{"distance":3,"edge_info":{"names":["Acme Road"],"shape":%q}}],"nodes":[]},
				{"edges":[{"distance":2,"edge_info":{"names":["Allen Avenue"]}}],"nodes":[{"administrative":{"state":"Lagos"}}]},
				{"edges":null,"nodes":null}]`, end)
		case 2:
			if len(body.Locations) != 1 || body.Locations[0].Lat != 6.6031 || body.Locations[0].Lon != 3.3519 {
				t.Errorf("second call located %+v, want the street's end node", body.Locations)
			}
			_, _ = w.Write([]byte(`[{"edges":[],"nodes":[{"administrative":{"state":"Lagos"}}]}]`))
		default:
			t.Errorf("unexpected call %d", calls)
		}
	}))
	defer server.Close()

	locator := NewValhallaPlaceLocator(valhalla.NewClient(server.URL, nil))
	keys := []application.PlaceKey{application.PlaceKeyOf(6.60276, 3.35144), application.PlaceKeyOf(6.60778, 3.35468), application.PlaceKeyOf(4, 4)}
	got, err := locator.PlaceLabels(context.Background(), keys)
	if err != nil {
		t.Fatalf("PlaceLabels: %v", err)
	}
	want := []string{"Acme Road, Lagos", "Allen Avenue, Lagos", ""}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
}

func TestPlaceLabelsFailsWhenValhallaDoes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	_, err := NewValhallaPlaceLocator(valhalla.NewClient(server.URL, nil)).PlaceLabels(context.Background(), []application.PlaceKey{application.PlaceKeyOf(6.6, 3.35)})
	if err == nil {
		t.Fatal("want an error so the sweep retries later")
	}
}
