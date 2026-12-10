package infrastructure

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFleetLiveScopeClient_FailsClosed(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		owned int
	}{
		{"missing list", `{"data":{}}`, 0},
		{"null list", `{"data":{"vehicleIds":null}}`, 0},
		{"empty list", `{"data":{"vehicleIds":[]}}`, 0},
		{"bare body without list", `{}`, 0},
		{"owned vehicles", `{"data":{"vehicleIds":["veh_1","veh_2"]}}`, 2},
	}
	for _, tc := range cases {
		fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, tc.body)
		}))
		ids, whole, err := NewFleetLiveScopeClient(fleet.URL, snapshotCaller(t)).VehicleScope(context.Background(), "t1", "u1")
		fleet.Close()
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if whole || len(ids) != tc.owned {
			t.Errorf("%s: got ids=%v whole=%v, want %d owned and not whole", tc.name, ids, whole, tc.owned)
		}
	}
}
