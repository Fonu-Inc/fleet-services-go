package identity

import "testing"

func TestOwnerOperatorLedOrganisation(t *testing.T) {
	for orgType, want := range map[string]bool{
		"owner_operator": true, "fleet_provider": true, " fleet_provider ": true,
		"enterprise": false, "aggregator": false, "": false,
	} {
		if got := OwnerOperatorLedOrganisation(orgType); got != want {
			t.Errorf("OwnerOperatorLedOrganisation(%q) = %v, want %v", orgType, got, want)
		}
	}
}
