package notificationhttp

import (
	"testing"

	httpx "github.com/truckmoov/services-go/pkg/http"
)

func TestTenantWideMessagingIsHiddenFromCallersWithNoAccess(t *testing.T) {
	cases := []struct {
		role, organizationType, service string
		want                            bool
	}{
		{"OWNER_OPERATOR", "enterprise", "", true},
		{"OWNER_OPERATOR", "", "", true},
		{"owner_operator", "fleet_provider", "", true},
		{"DISPATCHER", "aggregator", "", true},
		{"OWNER_OPERATOR", "owner_operator", "", false},
		{"ENTERPRISE_ADMIN", "enterprise", "", false},
		{"DISPATCHER", "", "", false},
		{"DISPATCHER", "fleet_provider", "fleet", false},
	}
	for _, c := range cases {
		claims := &httpx.AuthClaims{Role: c.role, OrganizationType: c.organizationType, Service: c.service}
		if got := hasNoTenantAccess(claims); got != c.want {
			t.Errorf("%s in %q: got %v, want %v", c.role, c.organizationType, got, c.want)
		}
	}
}
