package identity

import "testing"

func TestOwnerOperatorLedOrganisation(t *testing.T) {
	for orgType, want := range map[string]bool{
		"owner_operator": true, " owner_operator ": true,
		"fleet_provider": false, "enterprise": false, "aggregator": false, "": false,
	} {
		if got := OwnerOperatorLedOrganisation(orgType); got != want {
			t.Errorf("OwnerOperatorLedOrganisation(%q) = %v, want %v", orgType, got, want)
		}
	}
}

func TestNoTenantAccess(t *testing.T) {
	cases := []struct {
		role, organizationType string
		want                   bool
	}{
		{"OWNER_OPERATOR", "owner_operator", false},
		{"OWNER_OPERATOR", "enterprise", true},
		{"OWNER_OPERATOR", "fleet_provider", true},
		{"owner_operator", "", true},
		{"ENTERPRISE_ADMIN", "enterprise", false},
		{"ENTERPRISE_ADMIN", "fleet_provider", true},
		{"DISPATCHER", "aggregator", true},
		{"DISPATCHER", "owner_operator", false},
		{"DISPATCHER", "", false},
	}
	for _, c := range cases {
		if got := NoTenantAccess(c.role, c.organizationType); got != c.want {
			t.Errorf("NoTenantAccess(%q, %q) = %v, want %v", c.role, c.organizationType, got, c.want)
		}
	}
}
