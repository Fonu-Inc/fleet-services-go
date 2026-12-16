package trackinghttp

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const (
	maxStateVehicles = 500
	stateLookback    = 30 * 24 * time.Hour
)

type vehicleState struct {
	VehicleID      string   `json:"vehicle_id"`
	ObservedAt     string   `json:"observed_at"`
	FixTime        string   `json:"fix_time,omitempty"`
	GPSValid       bool     `json:"gps_valid"`
	Satellites     *float64 `json:"satellites,omitempty"`
	EngineOn       *bool    `json:"engine_on,omitempty"`
	SignalStrength *float64 `json:"signal_strength,omitempty"`
	BatteryLevel   *float64 `json:"battery_level,omitempty"`
	BatteryVoltage *float64 `json:"battery_voltage,omitempty"`
	PowerVoltage   *float64 `json:"power_voltage,omitempty"`
	FuelLevel      *float64 `json:"fuel_level,omitempty"`
	OdometerKM     *float64 `json:"odometer_km,omitempty"`
	Alarm          string   `json:"alarm,omitempty"`
	Protocol       string   `json:"protocol,omitempty"`
}

func (h *Handler) traceQuery(w http.ResponseWriter, r *http.Request) (string, bool) {
	if h.vehicleTrace == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "telemetry query is not configured")
		return "", false
	}
	if !allowMethod(w, r, http.MethodGet) {
		return "", false
	}
	tenantID, ok := requireTenant(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return "", false
	}
	return tenantID, true
}

// vehicleTraceHandler is GET /tracking/vehicles/{id}/trace?from=&to= (RFC 3339, at most 31 days).
func (h *Handler) vehicleTraceHandler(w http.ResponseWriter, r *http.Request, vehicleID string) {
	tenantID, ok := h.traceQuery(w, r)
	if !ok {
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil && !scope[vehicleID] {
		httpx.NotFound(w, r)
		return
	}
	from, errFrom := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, errTo := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if errFrom != nil || errTo != nil {
		httpx.WriteError(w, http.StatusBadRequest, "from and to must be RFC 3339 times")
		return
	}
	trace, err := h.vehicleTrace.Trace(r.Context(), tenantID, vehicleID, from, to)
	if errors.Is(err, application.ErrInvalidTraceRange) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read the trace")
		return
	}
	httpx.WriteOK(w, http.StatusOK, trace)
}

// vehicleStateHandler is GET /tracking/vehicles/state?vehicle_ids=a,b: each vehicle's newest report in the last 30 days.
func (h *Handler) vehicleStateHandler(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := h.traceQuery(w, r)
	if !ok {
		return
	}
	vehicleIDs := []string{}
	for _, id := range strings.Split(r.URL.Query().Get("vehicle_ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			vehicleIDs = append(vehicleIDs, id)
		}
	}
	if len(vehicleIDs) > maxStateVehicles {
		httpx.WriteError(w, http.StatusBadRequest, "at most 500 vehicle_ids")
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil {
		owned := vehicleIDs[:0]
		for _, id := range vehicleIDs {
			if scope[id] {
				owned = append(owned, id)
			}
		}
		vehicleIDs = owned
	}
	samples, err := h.vehicleTrace.LatestState(r.Context(), tenantID, vehicleIDs, time.Now().Add(-stateLookback))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read vehicle state")
		return
	}
	items := make([]vehicleState, 0, len(samples))
	for _, id := range vehicleIDs {
		s, found := samples[id]
		if !found {
			continue
		}
		state := vehicleState{
			VehicleID: id, ObservedAt: s.ObservedAt.UTC().Format(time.RFC3339), GPSValid: !s.NoFix,
			Satellites: s.Satellites, EngineOn: s.EngineOn, SignalStrength: s.SignalStrength, BatteryLevel: s.BatteryLevel,
			BatteryVoltage: s.BatteryVoltage, PowerVoltage: s.PowerVoltage, FuelLevel: s.FuelLevel, Alarm: s.Alarm, Protocol: s.Protocol,
		}
		if s.FixTime != nil {
			state.FixTime = s.FixTime.UTC().Format(time.RFC3339)
		}
		if s.OdometerM != nil {
			km := *s.OdometerM / 1000
			state.OdometerKM = &km
		}
		items = append(items, state)
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"items": items})
}
