package infrastructure

import (
	"context"
	"net/url"
	"time"

	"github.com/truckmoov/services-go/pkg/identity"
)

const liveScopeTimeout = 3 * time.Second

type FleetLiveScopeClient struct {
	fleetURL string
	getter   serviceGetter
}

func NewFleetLiveScopeClient(fleetURL string, caller *identity.Caller) *FleetLiveScopeClient {
	return &FleetLiveScopeClient{fleetURL: trimURL(fleetURL), getter: newServiceGetter(caller, liveScopeTimeout)}
}

// VehicleScope is only asked about limited owner operators, so a missing list means no vehicles, never the whole tenant.
func (c *FleetLiveScopeClient) VehicleScope(ctx context.Context, tenantID, userID string) ([]string, error) {
	var scope struct {
		VehicleIDs []string `json:"vehicleIds"`
	}
	acting := identity.ActingFor{TenantID: tenantID, LegacyRole: "DISPATCHER"}
	if err := c.getter.getActing(ctx, c.fleetURL+"/fleet/internal/live-scope/"+url.PathEscape(userID), "fleet", acting, &scope); err != nil {
		return nil, err
	}
	return scope.VehicleIDs, nil
}
