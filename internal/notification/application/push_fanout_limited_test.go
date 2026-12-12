package application

import "testing"

func TestNoTenantAccessRecipient(t *testing.T) {
	cases := []struct {
		name      string
		recipient PushRecipient
		want      bool
	}{
		{"owner operator in an enterprise", PushRecipient{Role: "OWNER_OPERATOR", OrganizationType: "enterprise"}, true},
		{"owner operator in an unknown organisation", PushRecipient{Role: "OWNER_OPERATOR"}, true},
		{"anyone in a fleet provider", PushRecipient{Role: "DISPATCHER", OrganizationType: "fleet_provider"}, true},
		{"owner operator organisation founder", PushRecipient{Role: "OWNER_OPERATOR", OrganizationType: "owner_operator"}, false},
		{"dispatcher", PushRecipient{Role: "DISPATCHER", OrganizationType: "enterprise"}, false},
	}
	for _, tc := range cases {
		if got := noTenantAccess(tc.recipient); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
