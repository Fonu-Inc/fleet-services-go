package trackinghttp

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	httpx "github.com/truckmoov/services-go/pkg/http"
)

const (
	ownerOperatorRole             = "OWNER_OPERATOR"
	ownerOperatorOrganisationType = "owner_operator"
)

type vehicleScopeReader interface {
	VehicleScope(ctx context.Context, tenantID, userID string) (ids []string, whole bool, err error)
}

func (h *Handler) WithVehicleScope(reader vehicleScopeReader) *Handler {
	h.scopeReader = reader
	return h
}

// vehicleScope is nil for a caller who sees the whole tenant. An owner
// operator seated in someone else's organisation sees only the vehicles they
// own; an unknown organisation or a failed lookup narrows rather than widens.
func (h *Handler) vehicleScope(r *http.Request, tenantID string) map[string]bool {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims.Service != "" || !strings.EqualFold(strings.TrimSpace(claims.Role), ownerOperatorRole) {
		return nil
	}
	if claims.OrganizationType == ownerOperatorOrganisationType {
		return nil
	}
	scope := map[string]bool{}
	if h.scopeReader == nil {
		return scope
	}
	ids, whole, err := h.scopeReader.VehicleScope(r.Context(), tenantID, strings.TrimSpace(claims.Subject))
	if err != nil {
		slog.Warn("vehicle_scope_lookup_failed", "tenant_id", tenantID, "error", err.Error())
		return scope
	}
	if whole {
		return nil
	}
	for _, id := range ids {
		scope[id] = true
	}
	return scope
}

// inVehicleScope is whether every named vehicle is one the caller may act on.
// A nil scope is the whole tenant; naming no vehicle is outside a limited one.
func inVehicleScope(scope map[string]bool, vehicleIDs ...string) bool {
	if scope == nil {
		return true
	}
	if len(vehicleIDs) == 0 {
		return false
	}
	for _, id := range vehicleIDs {
		if !scope[id] {
			return false
		}
	}
	return true
}
