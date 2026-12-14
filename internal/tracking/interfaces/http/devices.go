package trackinghttp

import (
	"net/http"
	"strings"
	"time"

	httpx "github.com/truckmoov/services-go/pkg/http"
)

func (h *Handler) deviceResource(w http.ResponseWriter, r *http.Request) {
	if h.deviceTelemetryQueryUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "telemetry query is not configured")
		return
	}
	if !allowMethod(w, r, http.MethodGet) {
		return
	}
	tenantID, ok := requireTenant(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/tracking/devices/"), "/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	deviceID, tab := parts[0], parts[1]
	ctx := r.Context()
	query := h.deviceTelemetryQueryUseCase

	if scope := h.vehicleScope(r, tenantID); scope != nil {
		vehicleID, found, err := query.VehicleOf(ctx, tenantID, deviceID)
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !found || !scope[vehicleID] {
			httpx.NotFound(w, r)
			return
		}
	}

	var (
		payload any
		err     error
	)
	switch tab {
	case "overview":
		payload, err = query.Overview(ctx, tenantID, deviceID)
	case "connectivity":
		payload, err = query.Connectivity(ctx, tenantID, deviceID)
	case "telemetry":
		limit := parseLimit(r.URL.Query().Get("limit"))
		bucket := time.Duration(parseLimit(r.URL.Query().Get("bucket"))) * time.Second
		payload, err = query.Telemetry(ctx, tenantID, deviceID, limit, bucket)
	case "firmware":
		payload, err = query.Firmware(ctx, tenantID, deviceID)
	default:
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, payload)
}
