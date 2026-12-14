package dispatchhttp

import (
	"net/http"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

// decodeTenantPost is the shared prelude of the POST job actions: method, body, then tenant.
func decodeTenantPost[T any](w http.ResponseWriter, r *http.Request) (T, string, bool) {
	var zero T
	if !allowMethods(w, r, http.MethodPost) {
		return zero, "", false
	}
	req, ok := decodeRequest[T](w, r)
	if !ok {
		return zero, "", false
	}
	tenantID, ok := requireTenantID(w, r)
	return req, tenantID, ok
}

func (h *Handler) assignJob(w http.ResponseWriter, r *http.Request, jobID string) {
	req, tenantID, ok := decodeTenantPost[assignJobRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.AssignJob(r.Context(), application.AssignJobCommand{
		TenantID:    tenantID,
		JobID:       jobID,
		DriverID:    req.DriverID,
		DriverPhone: firstNonEmpty(req.DriverPhone, req.DriverPhoneAlt),
		VehicleID:   req.VehicleID,
		Reason:      req.Reason,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.assigned", "Dispatch job assigned", map[string]any{
		"driver_id":  req.DriverID,
		"vehicle_id": req.VehicleID,
		"reason":     req.Reason,
		"status":     job.Status,
	})
}

func (h *Handler) cancelJob(w http.ResponseWriter, r *http.Request, jobID string) {
	req, tenantID, ok := decodeTenantPost[cancelJobRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.CancelJob(r.Context(), application.CancelJobCommand{TenantID: tenantID, JobID: jobID, Reason: req.Reason})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.cancelled", "Dispatch job cancelled", map[string]any{
		"reason": req.Reason,
		"status": job.Status,
	})
}

func (h *Handler) acknowledgeJob(w http.ResponseWriter, r *http.Request, jobID string) {
	req, tenantID, ok := decodeTenantPost[acknowledgeJobRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.AcknowledgeJob(r.Context(), application.AcknowledgeJobCommand{TenantID: tenantID, JobID: jobID, DriverID: req.DriverID})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.acknowledged", "Dispatch job acknowledged", map[string]any{
		"driver_id": req.DriverID,
		"status":    job.Status,
	})
}

func (h *Handler) addPODAttachment(w http.ResponseWriter, r *http.Request, jobID string) {
	req, tenantID, ok := decodeTenantPost[addPODAttachmentRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.AddPODAttachment(r.Context(), application.AddJobPODAttachmentCommand{
		TenantID:   tenantID,
		JobID:      jobID,
		Kind:       req.Kind,
		URL:        req.URL,
		UploadedBy: req.UploadedBy,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.pod_attachment.added", "Job POD attachment added", map[string]any{
		"kind":        req.Kind,
		"url":         req.URL,
		"uploaded_by": req.UploadedBy,
	})
}

func (h *Handler) addJobNote(w http.ResponseWriter, r *http.Request, jobID string) {
	req, tenantID, ok := decodeTenantPost[addJobNoteRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.AddNote(r.Context(), application.AddJobNoteCommand{TenantID: tenantID, JobID: jobID, Text: req.Text, AuthorID: req.AuthorID})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.note.added", "Dispatch job note added", map[string]any{
		"author_id": req.AuthorID,
	})
}

func (h *Handler) updateJobStatus(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireDispatcher(w, r)
	if !ok {
		return
	}
	req, ok := decodeRequest[updateJobStatusRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.UpdateJobStatus(r.Context(), application.UpdateJobStatusCommand{TenantID: tenantID, JobID: jobID, Status: req.Status})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

// publishLegacyStatus serves integrations that still publish status events directly.
func (h *Handler) publishLegacyStatus(w http.ResponseWriter, r *http.Request) {
	req, tenantID, ok := decodeTenantPost[legacyStatusRequest](w, r)
	if !ok {
		return
	}
	result, err := h.publishJobStatusUseCase.Execute(r.Context(), application.PublishJobStatusChangedCommand{
		TenantID:          tenantID,
		JobID:             req.JobID,
		PreviousStatus:    req.PreviousStatus,
		NewStatus:         req.NewStatus,
		AssignedDriverID:  req.DriverID,
		AssignedVehicleID: req.VehicleID,
		Reason:            req.Reason,
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusAccepted, result)
}
