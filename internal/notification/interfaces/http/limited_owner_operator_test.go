package notificationhttp

import "testing"

func TestIsLimitedOwnerOperator(t *testing.T) {
	cases := []struct {
		role, organizationType string
		want                   bool
	}{
		{"OWNER_OPERATOR", "enterprise", true},
		{"OWNER_OPERATOR", "", true},
		{"owner_operator", "aggregator", true},
		{"OWNER_OPERATOR", "owner_operator", false},
		{"ENTERPRISE_ADMIN", "enterprise", false},
		{"DISPATCHER", "", false},
	}
	for _, c := range cases {
		if got := isLimitedOwnerOperator(c.role, c.organizationType); got != c.want {
			t.Errorf("%s in %q: got %v, want %v", c.role, c.organizationType, got, c.want)
		}
	}
}
