package trackinghttp

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const (
	maxStateVehicles = 500
	stateLookback    = 30 * 24 * time.Hour
	// readingLookback bounds how old a last-known ignition, battery, signal, power or
	// satellite reading may be; each comes back with its own time.
	readingLookback = 24 * time.Hour
)

type vehicleState struct {
	VehicleID        string   `json:"vehicle_id"`
	ObservedAt       string   `json:"observed_at"`
	FixTime          string   `json:"fix_time,omitempty"`
	GPSValid         bool     `json:"gps_valid"`
	Satellites       *float64 `json:"satellites,omitempty"`
	SatellitesAt     string   `json:"satellites_at,omitempty"`
	EngineOn         *bool    `json:"engine_on,omitempty"`
	EngineOnAt       string   `json:"engine_on_at,omitempty"`
	SignalStrength   *float64 `json:"signal_strength,omitempty"`
	SignalAt         string   `json:"signal_at,omitempty"`
	BatteryLevel     *float64 `json:"battery_level,omitempty"`
	BatteryAt        string   `json:"battery_at,omitempty"`
	BatteryVoltage   *float64 `json:"battery_voltage,omitempty"`
	BatteryVoltageAt string   `json:"battery_voltage_at,omitempty"`
	PowerVoltage     *float64 `json:"power_voltage,omitempty"`
	PowerVoltageAt   string   `json:"power_voltage_at,omitempty"`
	ExternalPower    *bool    `json:"external_power,omitempty"`
	ExternalPowerAt  string   `json:"external_power_at,omitempty"`
	FuelLevel        *float64 `json:"fuel_level,omitempty"`
	// OdometerKM is a vehicle odometer the device itself reports; most trackers send none.
	OdometerKM *float64 `json:"odometer_km,omitempty"`
	// DistanceTrackedKM is the distance the tracker has measured since it was installed.
	DistanceTrackedKM *float64 `json:"distance_tracked_km,omitempty"`
	Alarm             string   `json:"alarm,omitempty"`
	Protocol          string   `json:"protocol,omitempty"`
}

func (h *Handler) traceQuery(w http.ResponseWriter, r *http.Request) (*application.VehicleTraceUseCase, string, bool) {
	traces := h.vehicleTrace.Load()
	if traces == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "telemetry query is not configured")
		return nil, "", false
	}
	if !allowMethod(w, r, http.MethodGet) {
		return nil, "", false
	}
	tenantID, ok := requireTenant(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return nil, "", false
	}
	return traces, tenantID, true
}

// vehicleTraceHandler is GET /tracking/vehicles/{id}/trace?from=&to= (RFC 3339, at most 31 days).
func (h *Handler) vehicleTraceHandler(w http.ResponseWriter, r *http.Request, vehicleID string) {
	traces, tenantID, ok := h.traceQuery(w, r)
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
	trace, err := traces.Trace(r.Context(), tenantID, vehicleID, from, to)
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

// vehiclePlaybackHandler is GET /tracking/vehicles/{id}/playback?from=&to=&cursor= (RFC 3339, at most 7 days):
// every stored sample, a page at a time, with the range's events on the first page.
func (h *Handler) vehiclePlaybackHandler(w http.ResponseWriter, r *http.Request, vehicleID string) {
	traces, tenantID, ok := h.traceQuery(w, r)
	if !ok {
		return
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil && !scope[vehicleID] {
		httpx.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	from, errFrom := time.Parse(time.RFC3339, q.Get("from"))
	to, errTo := time.Parse(time.RFC3339, q.Get("to"))
	if errFrom != nil || errTo != nil {
		httpx.WriteError(w, http.StatusBadRequest, "from and to must be RFC 3339 times")
		return
	}
	playback, err := traces.Playback(r.Context(), tenantID, vehicleID, from, to, q.Get("cursor"))
	if errors.Is(err, application.ErrInvalidPlaybackRange) || errors.Is(err, application.ErrInvalidPlaybackCursor) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read the playback")
		return
	}
	httpx.WriteOK(w, http.StatusOK, playback)
}

// vehicleStateHandler is GET /tracking/vehicles/state?vehicle_ids=a,b: each vehicle's newest report in the last 30 days, with the last known partial readings of the last 24 hours.
func (h *Handler) vehicleStateHandler(w http.ResponseWriter, r *http.Request) {
	traces, tenantID, ok := h.traceQuery(w, r)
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
	now := time.Now()
	states, err := traces.LatestState(r.Context(), tenantID, vehicleIDs, now.Add(-stateLookback), now.Add(-readingLookback))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read vehicle state")
		return
	}
	items := make([]vehicleState, 0, len(states))
	for _, id := range vehicleIDs {
		st, found := states[id]
		if !found {
			continue
		}
		s := st.Sample
		state := vehicleState{
			VehicleID: id, ObservedAt: rfc3339(s.ObservedAt), GPSValid: !s.NoFix,
			FuelLevel: s.FuelLevel, Alarm: s.Alarm, Protocol: s.Protocol,
		}
		state.Satellites, state.SatellitesAt = knownValue(st.Satellites)
		state.EngineOn, state.EngineOnAt = knownValue(st.EngineOn)
		state.SignalStrength, state.SignalAt = knownValue(st.SignalStrength)
		state.BatteryLevel, state.BatteryAt = knownValue(st.BatteryLevel)
		state.BatteryVoltage, state.BatteryVoltageAt = knownValue(st.BatteryVoltage)
		state.PowerVoltage, state.PowerVoltageAt = knownValue(st.PowerVoltage)
		state.ExternalPower, state.ExternalPowerAt = knownValue(st.ExternalPower)
		if s.FixTime != nil {
			state.FixTime = rfc3339(*s.FixTime)
		}
		if s.OdometerM != nil {
			km := *s.OdometerM / 1000
			state.OdometerKM = &km
		}
		if s.DistanceM != nil {
			km := *s.DistanceM / 1000
			state.DistanceTrackedKM = &km
		}
		items = append(items, state)
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"items": items})
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func knownValue[T any](k *application.Known[T]) (*T, string) {
	if k == nil {
		return nil, ""
	}
	v := k.Value
	return &v, rfc3339(k.At)
}

// vehicleTripsHandler is GET /tracking/vehicles/trips?vehicle_ids=a,b&from=&to=: the journeys found in each vehicle's fixes, newest first.
func (h *Handler) vehicleTripsHandler(w http.ResponseWriter, r *http.Request) {
	traces, tenantID, ok := h.traceQuery(w, r)
	if !ok {
		return
	}
	vehicleIDs := []string{}
	for _, id := range strings.Split(r.URL.Query().Get("vehicle_ids"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			vehicleIDs = append(vehicleIDs, id)
		}
	}
	if scope := h.vehicleScope(r, tenantID); scope != nil && len(vehicleIDs) > 0 && !inVehicleScope(scope, vehicleIDs...) {
		httpx.NotFound(w, r)
		return
	}
	from, errFrom := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
	to, errTo := time.Parse(time.RFC3339, r.URL.Query().Get("to"))
	if errFrom != nil || errTo != nil {
		httpx.WriteError(w, http.StatusBadRequest, "from and to must be RFC 3339 times")
		return
	}
	trips, err := traces.Trips(r.Context(), tenantID, vehicleIDs, from, to, time.Now())
	if errors.Is(err, application.ErrInvalidTripsRequest) {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "could not read trips")
		return
	}
	sort.SliceStable(trips.Trips, func(i, j int) bool { return trips.Trips[i].StartedAt > trips.Trips[j].StartedAt })
	httpx.WriteOK(w, http.StatusOK, trips)
}
