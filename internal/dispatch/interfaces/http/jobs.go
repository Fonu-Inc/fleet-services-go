package dispatchhttp

import (
	"errors"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

func (h *Handler) requireJobLifecycle(w http.ResponseWriter) bool {
	if h.jobLifecycleUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job lifecycle is not configured")
		return false
	}
	return true
}

func (h *Handler) jobsCollection(w http.ResponseWriter, r *http.Request) {
	if !h.requireJobLifecycle(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.listJobs(w, r)
	case http.MethodPost:
		h.createJob(w, r)
	default:
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) jobResource(w http.ResponseWriter, r *http.Request) {
	if !h.requireJobLifecycle(w) {
		return
	}
	jobID, action, ok := parseJobResourcePath(r.URL.Path)
	if !ok {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}
	switch action {
	case "":
		switch r.Method {
		case http.MethodGet:
			h.getJob(w, r, jobID)
		case http.MethodPatch, http.MethodPut:
			h.updateJobDetails(w, r, jobID)
		case http.MethodDelete:
			h.deleteJob(w, r, jobID)
		default:
			httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		}
	case "scheduling":
		h.updateJobScheduling(w, r, jobID)
	case "assign":
		h.assignJob(w, r, jobID)
	case "cancel":
		h.cancelJob(w, r, jobID)
	case "acknowledge":
		h.acknowledgeJob(w, r, jobID)
	case "status":
		h.updateJobStatus(w, r, jobID)
	case "timeline":
		h.getJobTimeline(w, r, jobID)
	case "send-whatsapp-instruction":
		h.sendWhatsAppInstruction(w, r, jobID)
	case "driver-status-requests":
		h.createDriverStatusRequest(w, r, jobID)
	case "pod-attachments":
		h.addPODAttachment(w, r, jobID)
	case "notes":
		h.addJobNote(w, r, jobID)
	case "driver-instruction-outcome":
		h.recordDriverInstructionOutcome(w, r, jobID)
	case "resend-instruction":
		h.resendDriverInstruction(w, r, jobID)
	case "driver-link":
		h.driverTripLink(w, r, jobID)
	case "attachments":
		h.addJobAttachment(w, r, jobID)
	default:
		if attachmentID, isAttachment := strings.CutPrefix(action, "attachments/"); isAttachment {
			h.openJobAttachment(w, r, jobID, strings.Trim(attachmentID, "/"))
			return
		}
		if requestID, ok := driverStatusConfirmPath(action); ok {
			h.confirmDriverStatusRequest(w, r, jobID, requestID)
			return
		}
		httpx.WriteError(w, http.StatusNotFound, "not found")
	}
}

func parseJobResourcePath(path string) (jobID, action string, ok bool) {
	trimmed := strings.Trim(strings.TrimPrefix(path, "/dispatch/jobs/"), "/")
	if trimmed == "" {
		return "", "", false
	}
	jobID, action, _ = strings.Cut(trimmed, "/")
	return jobID, action, true
}

func driverStatusConfirmPath(action string) (string, bool) {
	if !strings.HasPrefix(action, "driver-status-requests/") || !strings.HasSuffix(action, "/confirm") {
		return "", false
	}
	requestID := strings.TrimSuffix(strings.TrimPrefix(action, "driver-status-requests/"), "/confirm")
	requestID = strings.Trim(requestID, "/")
	return requestID, requestID != ""
}

func (h *Handler) createJob(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeRequest[createJobRequest](w, r)
	if !ok {
		return
	}
	timeWindow, err := req.TimeWindow.toDomain()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	deadline, err := parseTimeValue(req.Deadline)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}

	job, err := h.jobLifecycleUseCase.CreateJob(r.Context(), application.CreateJobCommand{
		TenantID:                tenantID,
		JobID:                   req.JobID,
		Reference:               req.Reference,
		Pickup:                  req.pickupStop().toDomain(),
		Dropoff:                 req.dropoffStop().toDomain(),
		Stops:                   req.stops(),
		CargoType:               req.CargoType,
		CargoDescription:        req.CargoDescription,
		Cargo:                   req.Cargo.toDomain(),
		InitialNote:             req.initialNote(),
		AmountNgn:               req.amountNgn(),
		Deadline:                deadline,
		RequiredVehicleType:     req.RequiredVehicleType,
		LoadWeightKg:            req.loadWeightKg(),
		LoadVolumeM3:            req.LoadVolumeM3,
		EstimatedServiceMinutes: req.EstimatedServiceMinutes,
		Priority:                req.Priority,
		TimeWindow:              timeWindow,
		CreatedBy:               requestSubject(r),
	})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, application.ErrJobAlreadyExists) {
			status = http.StatusConflict
		}
		httpx.WriteError(w, status, err.Error())
		return
	}

	h.respondJob(w, r, http.StatusCreated, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.created", "Dispatch job created", map[string]any{
		"reference":           job.Reference,
		"assigned_driver_id":  job.AssignedDriverID,
		"assigned_vehicle_id": job.AssignedVehicleID,
		"status":              job.Status,
	})
}

func (h *Handler) listJobs(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := requireTenantID(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return
	}

	q := r.URL.Query()
	pageRequest, err := httpx.ParsePageRequest(q)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	createdFrom, err := parseOptionalTime(q.Get("created_from"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "created_from must be an RFC 3339 time")
		return
	}
	createdTo, err := parseOptionalTime(q.Get("created_to"))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "created_to must be an RFC 3339 time")
		return
	}

	jobs, err := h.jobLifecycleUseCase.ListJobs(r.Context(), tenantID, application.ListJobsFilter{
		Status:       q.Get("status"),
		Query:        q.Get("query"),
		DriverID:     q.Get("driver_id"),
		VehicleID:    q.Get("vehicle_id"),
		AmountFrom:   parseOptionalFloat(q.Get("amount_from")),
		AmountTo:     parseOptionalFloat(q.Get("amount_to")),
		Deadline:     parseOptionalDate(q.Get("deadline")),
		CreatedFrom:  createdFrom,
		CreatedTo:    createdTo,
		DeadlineFrom: parseOptionalInstant(q.Get("deadline_from")),
		DeadlineTo:   parseOptionalInstant(q.Get("deadline_to")),
		WeightFromKg: parseOptionalFloat(q.Get("weight_from")),
		WeightToKg:   parseOptionalFloat(q.Get("weight_to")),
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	page, meta := httpx.Paginate(jobs, pageRequest)
	// Service readers that only need ids and statuses skip the fleet name lookups.
	if q.Get("enrich") == "false" {
		httpx.WritePage(w, http.StatusOK, page, meta)
		return
	}
	httpx.WritePage(w, http.StatusOK, h.enrichJobs(r.Context(), tenantID, page), meta)
}

func (h *Handler) jobsSummary(w http.ResponseWriter, r *http.Request) {
	if !h.requireJobLifecycle(w) || !allowMethods(w, r, http.MethodGet) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return
	}
	summary, err := h.jobLifecycleUseCase.SummarizeJobs(r.Context(), tenantID)
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, summary)
}

func (h *Handler) activeJobsMap(w http.ResponseWriter, r *http.Request) {
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	if h.activeJobsMapUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "active jobs map is not configured")
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok || rejectClientTenantQuery(w, r) {
		return
	}
	result, err := h.activeJobsMapUseCase.Execute(r.Context(), tenantID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, result)
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request, jobID string) {
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.GetJob(r.Context(), tenantID, jobID)
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

func (h *Handler) getJobTimeline(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodGet) {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	timeline, err := h.jobLifecycleUseCase.GetTimeline(r.Context(), tenantID, jobID)
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"job_id": jobID, "timeline": timeline})
}

func (h *Handler) updateJobDetails(w http.ResponseWriter, r *http.Request, jobID string) {
	req, ok := decodeRequest[updateJobDetailsRequest](w, r)
	if !ok {
		return
	}
	patch, err := req.patch()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.UpdateDetails(r.Context(), application.UpdateJobDetailsCommand{TenantID: tenantID, JobID: jobID, Patch: patch})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.details.updated", "Dispatch job details updated", map[string]any{
		"amount_ngn": job.AmountNgn,
		"deadline":   job.Deadline,
	})
}

func (h *Handler) deleteJob(w http.ResponseWriter, r *http.Request, jobID string) {
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	if err := h.jobLifecycleUseCase.DeleteJob(r.Context(), application.DeleteJobCommand{TenantID: tenantID, JobID: jobID}); err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, nil)
	h.publishJobActivity(r, tenantID, jobID, "job.deleted", "Dispatch job deleted", nil)
}

func (h *Handler) updateJobScheduling(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPatch, http.MethodPut) {
		return
	}
	req, ok := decodeRequest[updateJobSchedulingRequest](w, r)
	if !ok {
		return
	}
	timeWindow, err := req.timeWindow()
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.UpdateScheduling(r.Context(), application.UpdateJobSchedulingCommand{
		TenantID:   tenantID,
		JobID:      jobID,
		Priority:   req.Priority,
		TimeWindow: timeWindow,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.scheduling.updated", "Dispatch job scheduling updated", map[string]any{
		"priority":    job.Priority,
		"time_window": job.TimeWindow,
	})
}

func (h *Handler) respondJob(w http.ResponseWriter, r *http.Request, status int, job domain.Job) {
	httpx.WriteOK(w, status, h.enrichJobs(r.Context(), job.TenantID, []domain.Job{job})[0])
}
