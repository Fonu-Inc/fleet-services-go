package notificationhttp

import "testing"

func TestWhatsAppSettingsOwnerOperatorOnlyInOwnOrganisation(t *testing.T) {
	cases := []struct {
		role, organizationType string
		want                   bool
	}{
		{"OWNER_OPERATOR", "owner_operator", true},
		{"OWNER_OPERATOR", "enterprise", false},
		{"OWNER_OPERATOR", "", false},
		{"OWNER_OPERATOR", "fleet_provider", false},
		{"ENTERPRISE_ADMIN", "enterprise", true},
		{"ENTERPRISE_ADMIN", "fleet_provider", false},
		{"OPERATIONS_MANAGER", "aggregator", false},
		{"DISPATCHER", "enterprise", false},
	}
	for _, c := range cases {
		if got := isWhatsAppSettingsCapableRole(c.role, c.organizationType); got != c.want {
			t.Errorf("%s in %q: got %v, want %v", c.role, c.organizationType, got, c.want)
		}
	}
}
