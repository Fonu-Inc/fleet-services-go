package trackinghttp

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const maxHistoryBatchVehicles = 500

type historyBatchRequest struct {
	VehicleIDs []string  `json:"vehicle_ids"`
	Since      time.Time `json:"since"`
}

func (h *Handler) vehicleQuery(w http.ResponseWriter, r *http.Request, method string) (string, bool) {
	if h.trackingQueryUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "tracking query is not configured")
		return "", false
	}
	if !allowMethod(w, r, method) {
		return "", false
	}
	tenantID, ok := requireTenant(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return "", false
	}
	return tenantID, true
}

func (h *Handler) listVehicles(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.vehicleQuery(w, r, http.MethodGet)
	if !ok {
		return
	}
	locations, err := h.trackingQueryUseCase.ListLatestLocations(r.Context(), tenantID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil {
		owned := make([]application.LatestLocation, 0, len(scope))
		for _, location := range locations {
			if scope[location.VehicleID] {
				owned = append(owned, location)
			}
		}
		locations = owned
	}
	httpx.WriteOK(w, http.StatusOK, locations)
}

func (h *Handler) vehiclesResource(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/tracking/vehicles/"), "/")
	if trimmed == "history/batch" {
		h.vehicleHistoryBatch(w, r)
		return
	}
	if trimmed == "state" {
		h.vehicleStateHandler(w, r)
		return
	}
	if trimmed == "trips" {
		h.vehicleTripsHandler(w, r)
		return
	}
	if parts := strings.Split(trimmed, "/"); trimmed != "" && len(parts) == 2 && parts[1] == "trace" {
		h.vehicleTraceHandler(w, r, parts[0])
		return
	}
	if parts := strings.Split(trimmed, "/"); trimmed != "" && len(parts) == 2 && parts[1] == "playback" {
		h.vehiclePlaybackHandler(w, r, parts[0])
		return
	}
	if parts := strings.Split(trimmed, "/"); trimmed != "" && len(parts) == 2 && parts[1] == "history" {
		h.vehicleHistory(w, r, parts[0])
		return
	}
	httpx.WriteError(w, http.StatusNotFound, "not found")
}

func (h *Handler) vehicleHistory(w http.ResponseWriter, r *http.Request, vehicleID string) {
	tenantID, ok := h.vehicleQuery(w, r, http.MethodGet)
	if !ok {
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil && !scope[vehicleID] {
		httpx.NotFound(w, r)
		return
	}
	history, err := h.trackingQueryUseCase.VehicleHistory(r.Context(), tenantID, vehicleID, parseLimit(r.URL.Query().Get("limit")))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"vehicle_id": vehicleID, "history": history})
}

func (h *Handler) vehicleHistoryBatch(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.vehicleQuery(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req historyBatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "body must be {vehicle_ids: string[], since: RFC 3339 time}")
		return
	}
	if req.Since.IsZero() {
		httpx.WriteError(w, http.StatusBadRequest, "since is required")
		return
	}
	if len(req.VehicleIDs) > maxHistoryBatchVehicles {
		httpx.WriteError(w, http.StatusBadRequest, "at most "+strconv.Itoa(maxHistoryBatchVehicles)+" vehicle_ids")
		return
	}
	vehicleIDs := req.VehicleIDs
	// A vehicle outside an owner operator's scope is left out, as if it had no trail.
	if scope := h.vehicleScope(r, tenantID); scope != nil {
		vehicleIDs = make([]string, 0, len(req.VehicleIDs))
		for _, id := range req.VehicleIDs {
			if scope[id] {
				vehicleIDs = append(vehicleIDs, id)
			}
		}
	}
	trails, err := h.trackingQueryUseCase.VehicleHistorySince(r.Context(), tenantID, vehicleIDs, req.Since)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]map[string]any, 0, len(trails))
	for _, id := range vehicleIDs {
		if trail, ok := trails[id]; ok {
			items = append(items, map[string]any{"vehicle_id": id, "history": trail})
		}
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"items": items})
}

func parseLimit(value string) int {
	limit, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return limit
}
