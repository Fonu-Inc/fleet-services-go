package dispatchhttp

import (
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type routeLocationRequest struct {
	Label     string  `json:"label,omitempty"`
	Address   string  `json:"address,omitempty"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type vehicleProfileRequest struct {
	VehicleID        string  `json:"vehicle_id,omitempty"`
	VehicleType      string  `json:"vehicle_type,omitempty"`
	CapacityWeightKg float64 `json:"capacity_weight_kg,omitempty"`
	CapacityVolumeM3 float64 `json:"capacity_volume_m3,omitempty"`
	AverageSpeedKPH  float64 `json:"average_speed_kph,omitempty"`
}

type driverShiftRequest struct {
	Start *string `json:"start,omitempty"`
	End   *string `json:"end,omitempty"`
}

type optimizeRouteRequest struct {
	JobIDs        []string              `json:"job_ids"`
	Origin        routeLocationRequest  `json:"origin"`
	Vehicle       vehicleProfileRequest `json:"vehicle"`
	DriverShift   driverShiftRequest    `json:"driver_shift,omitempty"`
	DepartureTime *string               `json:"departure_time,omitempty"`
}

func (d driverShiftRequest) toDomain() (application.DriverShift, error) {
	start, err := parseTimeValue(d.Start)
	if err != nil {
		return application.DriverShift{}, err
	}
	end, err := parseTimeValue(d.End)
	if err != nil {
		return application.DriverShift{}, err
	}
	return application.DriverShift{Start: start, End: end}, nil
}

func (h *Handler) optimizeRoute(w http.ResponseWriter, r *http.Request) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	req, ok := decodeRequest[optimizeRouteRequest](w, r)
	if !ok {
		return
	}
	if h.routingUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "routing is not configured")
		return
	}
	departureTime, err := parseTimeValue(req.DepartureTime)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	driverShift, err := req.DriverShift.toDomain()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	plan, err := h.routingUseCase.OptimizeRoute(r.Context(), application.OptimizeRouteCommand{
		// The use case falls back to the default tenant when the token carries none.
		TenantID: strings.TrimSpace(httpx.TenantIDFromRequest(r)),
		JobIDs:   req.JobIDs,
		Origin: application.RouteLocation{
			Label:     req.Origin.Label,
			Address:   req.Origin.Address,
			Latitude:  req.Origin.Latitude,
			Longitude: req.Origin.Longitude,
		},
		Vehicle: application.RouteVehicleProfile{
			VehicleID:        req.Vehicle.VehicleID,
			VehicleType:      req.Vehicle.VehicleType,
			CapacityWeightKg: req.Vehicle.CapacityWeightKg,
			CapacityVolumeM3: req.Vehicle.CapacityVolumeM3,
			AverageSpeedKPH:  req.Vehicle.AverageSpeedKPH,
		},
		DriverShift:   driverShift,
		DepartureTime: departureTime,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, plan)
}
