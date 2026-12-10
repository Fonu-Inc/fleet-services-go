package infrastructure

import (
	"context"
	"slices"
	"testing"
)

func TestOwnedVehicleDriverIDs(t *testing.T) {
	client := fleetVehiclesServer(t, 200, `{"data":[
		{"id":"v1","ownerOperatorId":"oo-1","assignedDriverId":"d1"},
		{"id":"v2","ownerOperatorId":"oo-2","assignedDriverId":"d2"},
		{"id":"v3","ownerOperatorId":"oo-1","assignedDriverId":null},
		{"id":"v4","ownerOperatorId":null,"assignedDriverId":"d4"}
	]}`)
	cases := []struct {
		owner string
		want  []string
	}{
		{"oo-1", []string{"d1"}},
		{"oo-2", []string{"d2"}},
		{"oo-3", []string{}},
		{" ", []string{}},
	}
	for _, tc := range cases {
		got, err := client.OwnedVehicleDriverIDs(context.Background(), "tenant-1", tc.owner)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("owner %q: got %v err=%v, want %v", tc.owner, got, err, tc.want)
		}
	}
}
