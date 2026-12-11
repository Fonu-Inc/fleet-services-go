package dispatchhttp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

// A driver trip link lets the driver on a job move it forward from their phone,
// without an account: the token names the tenant, job and driver and is signed.
// It stops working once the job is given to another driver or is finished.

var driverTripSteps = map[domain.JobStatus]domain.JobStatus{
	"assigned": "en-route",
	"en-route": "arrived",
	"arrived":  "loaded",
	"loaded":   "delivered",
}

func (h *Handler) WithDriverTripSecret(secret string) *Handler {
	h.driverTripSecret = []byte(secret)
	return h
}

func (h *Handler) driverTripToken(tenantID, jobID, driverID string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(tenantID + "|" + jobID + "|" + driverID))
	return payload + "." + h.driverTripSig(payload)
}

func (h *Handler) driverTripSig(payload string) string {
	mac := hmac.New(sha256.New, append([]byte("driver-trip:"), h.driverTripSecret...))
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:32]
}

func (h *Handler) parseDriverTripToken(token string) (tenantID, jobID, driverID string, ok bool) {
	payload, sig, found := strings.Cut(token, ".")
	if !found || len(h.driverTripSecret) == 0 || !hmac.Equal([]byte(sig), []byte(h.driverTripSig(payload))) {
		return "", "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", "", false
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

type driverTripView struct {
	Reference string           `json:"reference"`
	Status    domain.JobStatus `json:"status"`
	Next      domain.JobStatus `json:"next,omitempty"`
	Pickup    domain.JobStop   `json:"pickup"`
	Stops     []domain.JobStop `json:"stops,omitempty"`
	Dropoff   domain.JobStop   `json:"dropoff"`
	Cargo     string           `json:"cargo,omitempty"`
}

func tripView(job domain.Job) driverTripView {
	return driverTripView{
		Reference: firstNonEmptyDispatchValue(job.Reference, job.ID),
		Status:    job.Status,
		Next:      driverTripSteps[job.Status],
		Pickup:    job.Pickup,
		Stops:     job.Stops,
		Dropoff:   job.Dropoff,
		Cargo:     firstNonEmptyDispatchValue(job.CargoDescription, job.CargoType),
	}
}

// driverTripLink answers GET /dispatch/jobs/{id}/driver-link for the job's dispatcher.
func (h *Handler) driverTripLink(w http.ResponseWriter, r *http.Request, jobID string) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tenantID, ok := h.jobActorTenantID(w, r, jobID)
	if !ok {
		return
	}
	if len(h.driverTripSecret) == 0 {
		httpx.WriteError(w, http.StatusServiceUnavailable, "driver links are not configured")
		return
	}
	job, err := h.jobLifecycleUseCase.GetJob(r.Context(), tenantID, jobID)
	if err != nil {
		respondLifecycleError(w, err)
		return
	}
	if job.AssignedDriverID == "" {
		httpx.WriteError(w, http.StatusConflict, "assign a driver first")
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]string{"token": h.driverTripToken(tenantID, job.ID, job.AssignedDriverID)})
}

// driverTrip serves GET and POST /dispatch/driver-trips/{token}[/status] without an account.
func (h *Handler) driverTrip(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/dispatch/driver-trips/")
	token, action, _ := strings.Cut(rest, "/")
	tenantID, jobID, driverID, ok := h.parseDriverTripToken(token)
	if !ok || h.jobLifecycleUseCase == nil {
		httpx.NotFound(w, r)
		return
	}
	job, err := h.jobLifecycleUseCase.GetJob(r.Context(), tenantID, jobID)
	if err != nil || job.AssignedDriverID != driverID {
		httpx.NotFound(w, r)
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		httpx.WriteOK(w, http.StatusOK, tripView(job))
	case action == "status" && r.Method == http.MethodPost:
		var req struct {
			Status domain.JobStatus `json:"status"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil || req.Status == "" || driverTripSteps[job.Status] != req.Status {
			httpx.WriteError(w, http.StatusConflict, "that step is not next for this trip")
			return
		}
		updated, err := h.jobLifecycleUseCase.UpdateJobStatus(r.Context(), application.UpdateJobStatusCommand{
			TenantID: tenantID,
			JobID:    jobID,
			Status:   string(req.Status),
		})
		if err != nil {
			respondLifecycleError(w, err)
			return
		}
		httpx.WriteOK(w, http.StatusOK, tripView(updated))
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
