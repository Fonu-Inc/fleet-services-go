package trackinghttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const defaultDailyDays = 30

type tripStatsRequest struct {
	Trips []application.TripWindow `json:"trips"`
}

func (h *Handler) tripQuery(w http.ResponseWriter, r *http.Request, method string) (*application.TripStatsUseCase, string, bool) {
	tripStats := h.tripStats.Load()
	if tripStats == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "telemetry query is not configured")
		return nil, "", false
	}
	if !allowMethod(w, r, method) {
		return nil, "", false
	}
	tenantID, ok := requireTenant(w, r)
	return tripStats, tenantID, ok
}

func (h *Handler) dailyDrivingHandler(w http.ResponseWriter, r *http.Request) {
	tripStats, tenantID, ok := h.tripQuery(w, r, http.MethodGet)
	if !ok {
		return
	}
	vehicleIDs := []string{}
	for _, id := range strings.Split(r.URL.Query().Get("vehicle_ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			vehicleIDs = append(vehicleIDs, id)
		}
	}
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil {
		days = defaultDailyDays
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil && len(vehicleIDs) > 0 && !inVehicleScope(scope, vehicleIDs...) {
		httpx.NotFound(w, r)
		return
	}
	rows, err := tripStats.Daily(r.Context(), tenantID, vehicleIDs, days, requestLocation(r.URL.Query().Get("tz")))
	if errors.Is(err, application.ErrInvalidDailyRequest) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read daily driving")
		return
	}
	httpx.WriteOK(w, http.StatusOK, rows)
}

func (h *Handler) tripStatsHandler(w http.ResponseWriter, r *http.Request) {
	tripStats, tenantID, ok := h.tripQuery(w, r, http.MethodPost)
	if !ok {
		return
	}
	var req tripStatsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Trips) > application.MaxTripWindows {
		httpx.WriteError(w, http.StatusBadRequest, "at most 100 trips per request")
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil {
		vehicleIDs := make([]string, 0, len(req.Trips))
		for _, trip := range req.Trips {
			vehicleIDs = append(vehicleIDs, trip.VehicleID)
		}
		if len(vehicleIDs) > 0 && !inVehicleScope(scope, vehicleIDs...) {
			httpx.NotFound(w, r)
			return
		}
	}
	stats, err := tripStats.Stats(r.Context(), tenantID, req.Trips)
	if errors.Is(err, application.ErrInvalidTripWindow) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read trip positions")
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"trips": stats})
}

// requestLocation is the caller's IANA time zone (?tz=Africa/Lagos), or UTC when it is missing or unknown.
func requestLocation(name string) *time.Location {
	name = strings.TrimSpace(name)
	if name == "" || name == "Local" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}
