package application

import "testing"

func TestLimitedOwnerOperator(t *testing.T) {
	cases := []struct {
		name      string
		recipient PushRecipient
		want      bool
	}{
		{"guest owner operator", PushRecipient{Role: "OWNER_OPERATOR", OrganizationType: "enterprise"}, true},
		{"unknown organisation", PushRecipient{Role: "OWNER_OPERATOR"}, true},
		{"owner operator organisation founder", PushRecipient{Role: "OWNER_OPERATOR", OrganizationType: "owner_operator"}, false},
		{"dispatcher", PushRecipient{Role: "DISPATCHER", OrganizationType: "enterprise"}, false},
	}
	for _, tc := range cases {
		if got := limitedOwnerOperator(tc.recipient); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
