package infrastructure

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/identity"
)

// FleetLiveScopeClient asks fleet which vehicles a user's live views may show,
// the same live-scope the realtime gateway uses.
type FleetLiveScopeClient struct {
	fleetURL string
	getter   serviceGetter
}

func NewFleetLiveScopeClient(fleetURL string, caller *identity.Caller) *FleetLiveScopeClient {
	return &FleetLiveScopeClient{
		fleetURL: strings.TrimRight(strings.TrimSpace(fleetURL), "/"),
		getter:   serviceGetter{caller: caller, client: &http.Client{Timeout: 3 * time.Second}},
	}
}

// VehicleScope is whole=true for the whole tenant, else the vehicle ids the user owns.
func (c *FleetLiveScopeClient) VehicleScope(ctx context.Context, tenantID, userID string) ([]string, bool, error) {
	var scope struct {
		VehicleIDs *[]string `json:"vehicleIds"`
	}
	acting := identity.ActingFor{TenantID: tenantID, LegacyRole: "DISPATCHER"}
	if err := c.getter.getActing(ctx, c.fleetURL+"/fleet/internal/live-scope/"+url.PathEscape(userID), "fleet", acting, &scope); err != nil {
		return nil, false, err
	}
	if scope.VehicleIDs == nil {
		return nil, true, nil
	}
	return *scope.VehicleIDs, false, nil
}
