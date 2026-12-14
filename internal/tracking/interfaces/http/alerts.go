package trackinghttp

import (
	"encoding/json"
	"net/http"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type alertRequest struct {
	TenantID  string `json:"tenant_id"`
	AlertType string `json:"alert_type"`
	Severity  string `json:"severity"`
	VehicleID string `json:"vehicle_id,omitempty"`
	JobID     string `json:"job_id,omitempty"`
	Details   any    `json:"details,omitempty"`
}

func (h *Handler) alert(w http.ResponseWriter, r *http.Request) {
	if !allowMethod(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireTenant(w, r)
	if !ok {
		return
	}
	var req alertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !inVehicleScope(h.vehicleScope(r, tenantID), req.VehicleID) {
		httpx.NotFound(w, r)
		return
	}

	result, err := h.publishAlertUseCase.Execute(r.Context(), application.PublishAlertCommand{
		TenantID:  tenantID,
		AlertType: req.AlertType,
		Severity:  req.Severity,
		VehicleID: req.VehicleID,
		JobID:     req.JobID,
		Details:   req.Details,
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	httpx.WriteOK(w, http.StatusAccepted, result)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "tracking",
		Action:     "tracking.alert.published",
		EntityType: "alert",
		EntityID:   result.AlertID,
		Summary:    "Tracking alert published",
		Metadata: map[string]any{
			"alert_type": req.AlertType,
			"severity":   req.Severity,
			"vehicle_id": req.VehicleID,
			"job_id":     req.JobID,
			"subject":    result.Subject,
			"event_id":   result.EventID,
		},
	})
}
