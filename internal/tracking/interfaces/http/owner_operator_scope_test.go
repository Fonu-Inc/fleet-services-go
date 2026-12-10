package trackinghttp

import "testing"

func TestInVehicleScope(t *testing.T) {
	owned := map[string]bool{"veh_1": true, "veh_2": true}
	cases := []struct {
		name     string
		scope    map[string]bool
		vehicles []string
		want     bool
	}{
		{"whole tenant", nil, []string{"veh_9"}, true},
		{"whole tenant, no vehicle", nil, nil, true},
		{"own vehicle", owned, []string{"veh_1"}, true},
		{"all own vehicles", owned, []string{"veh_1", "veh_2"}, true},
		{"another owner's vehicle", owned, []string{"veh_9"}, false},
		{"one foreign among own", owned, []string{"veh_1", "veh_9"}, false},
		{"no vehicle named", owned, []string{""}, false},
		{"empty scope", map[string]bool{}, []string{"veh_1"}, false},
	}
	for _, tc := range cases {
		if got := inVehicleScope(tc.scope, tc.vehicles...); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
