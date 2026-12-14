package dispatchhttp

import (
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type headerMediaRequest struct {
	Type     string `json:"type,omitempty"`
	Link     string `json:"link,omitempty"`
	ID       string `json:"id,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type buttonParameterRequest struct {
	Index   int    `json:"index"`
	Type    string `json:"type,omitempty"`
	Text    string `json:"text,omitempty"`
	Payload string `json:"payload,omitempty"`
}

// The *Alt fields accept the camelCase spellings older clients send.

type sendJobInstructionRequest struct {
	DriverID            string                   `json:"driver_id,omitempty"`
	DriverIDAlt         string                   `json:"driverId,omitempty"`
	To                  string                   `json:"to,omitempty"`
	Recipient           string                   `json:"recipient,omitempty"`
	TemplateName        string                   `json:"template_name,omitempty"`
	TemplateNameAlt     string                   `json:"templateName,omitempty"`
	Language            string                   `json:"language,omitempty"`
	DriverName          string                   `json:"driver_name,omitempty"`
	DriverNameAlt       string                   `json:"driverName,omitempty"`
	HeaderMedia         *headerMediaRequest      `json:"header_media,omitempty"`
	HeaderMediaAlt      *headerMediaRequest      `json:"headerMedia,omitempty"`
	ButtonParameters    []buttonParameterRequest `json:"button_parameters,omitempty"`
	ButtonParametersAlt []buttonParameterRequest `json:"buttonParameters,omitempty"`
}

func (r sendJobInstructionRequest) headerMedia() *application.JobInstructionHeaderMedia {
	media := r.HeaderMedia
	if media == nil {
		media = r.HeaderMediaAlt
	}
	if media == nil {
		return nil
	}
	return &application.JobInstructionHeaderMedia{
		Type:     strings.TrimSpace(media.Type),
		Link:     strings.TrimSpace(media.Link),
		ID:       strings.TrimSpace(media.ID),
		Filename: strings.TrimSpace(media.Filename),
	}
}

func (r sendJobInstructionRequest) buttonParameters() []application.JobInstructionButtonParameter {
	selected := r.ButtonParameters
	if len(selected) == 0 {
		selected = r.ButtonParametersAlt
	}
	if len(selected) == 0 {
		return nil
	}
	parameters := make([]application.JobInstructionButtonParameter, 0, len(selected))
	for _, parameter := range selected {
		parameters = append(parameters, application.JobInstructionButtonParameter{
			Index:   parameter.Index,
			Type:    strings.TrimSpace(parameter.Type),
			Text:    strings.TrimSpace(parameter.Text),
			Payload: strings.TrimSpace(parameter.Payload),
		})
	}
	return parameters
}

type createDriverStatusRequestRequest struct {
	DriverID           string `json:"driver_id,omitempty"`
	DriverIDAlt        string `json:"driverId,omitempty"`
	DriverPhone        string `json:"driver_phone,omitempty"`
	DriverPhoneAlt     string `json:"driverPhone,omitempty"`
	Keyword            string `json:"keyword,omitempty"`
	RawMessage         string `json:"raw_message,omitempty"`
	RawMessageAlt      string `json:"rawMessage,omitempty"`
	SourceMessageID    string `json:"source_message_id,omitempty"`
	SourceMessageIDAlt string `json:"sourceMessageID,omitempty"`
	Channel            string `json:"channel,omitempty"`
}

type driverInstructionOutcomeRequest struct {
	DriverID string `json:"driver_id"`
	Outcome  string `json:"outcome"`
	Channel  string `json:"channel,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func (h *Handler) sendWhatsAppInstruction(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	if h.sendJobInstructionUseCase == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "job instruction sending is not configured")
		return
	}
	req, ok := decodeRequest[sendJobInstructionRequest](w, r)
	if !ok {
		return
	}
	tenantID, ok := requireTenantID(w, r)
	if !ok {
		return
	}

	driverID := firstNonEmpty(req.DriverID, req.DriverIDAlt)
	templateName := firstNonEmpty(req.TemplateName, req.TemplateNameAlt)
	// The recipient is only a cross-check: it must match the phone stored on the job.
	job, err := h.sendJobInstructionUseCase.Execute(r.Context(), application.SendJobInstructionCommand{
		TenantID:         tenantID,
		JobID:            jobID,
		DriverID:         driverID,
		Recipient:        firstNonEmpty(req.To, req.Recipient),
		TemplateName:     templateName,
		Language:         strings.TrimSpace(req.Language),
		DriverName:       firstNonEmpty(req.DriverName, req.DriverNameAlt),
		HeaderMedia:      req.headerMedia(),
		ButtonParameters: req.buttonParameters(),
	})
	if err != nil {
		writeUseCaseError(w, err, http.StatusBadGateway)
		return
	}

	h.respondJob(w, r, http.StatusOK, job)
	h.publishJobActivity(r, tenantID, job.ID, "job.whatsapp_instruction.sent", "WhatsApp job instruction sent", map[string]any{
		"driver_id":     driverID,
		"template_name": templateName,
		"status":        job.Status,
	})
}

// recordDriverInstructionOutcome lets the notification service report whether the driver was really messaged.
func (h *Handler) recordDriverInstructionOutcome(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || claims.Service != "notification" || strings.TrimSpace(claims.TenantID) == "" {
		httpx.NotFound(w, r)
		return
	}
	req, ok := decodeRequest[driverInstructionOutcomeRequest](w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.RecordDriverInstructionOutcome(r.Context(), application.RecordDriverInstructionOutcomeCommand{
		TenantID: strings.TrimSpace(claims.TenantID),
		JobID:    jobID,
		DriverID: req.DriverID,
		Outcome:  application.DriverInstructionOutcome(strings.TrimSpace(req.Outcome)),
		Channel:  firstNonEmpty(req.Channel, "whatsapp"),
		Reason:   req.Reason,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

func (h *Handler) resendDriverInstruction(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireDispatcher(w, r)
	if !ok {
		return
	}
	job, err := h.jobLifecycleUseCase.ResendDriverInstruction(r.Context(), tenantID, jobID)
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	h.respondJob(w, r, http.StatusOK, job)
}

func (h *Handler) createDriverStatusRequest(w http.ResponseWriter, r *http.Request, jobID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireDispatcher(w, r)
	if !ok {
		return
	}
	req, ok := decodeRequest[createDriverStatusRequestRequest](w, r)
	if !ok {
		return
	}
	job, request, err := h.jobLifecycleUseCase.CreateDriverStatusRequest(r.Context(), application.CreateDriverStatusRequestCommand{
		TenantID:        tenantID,
		JobID:           jobID,
		DriverID:        firstNonEmpty(req.DriverID, req.DriverIDAlt),
		DriverPhone:     firstNonEmpty(req.DriverPhone, req.DriverPhoneAlt),
		Keyword:         strings.TrimSpace(req.Keyword),
		RawMessage:      firstNonEmpty(req.RawMessage, req.RawMessageAlt),
		SourceMessageID: firstNonEmpty(req.SourceMessageID, req.SourceMessageIDAlt),
		Channel:         firstNonEmpty(req.Channel, "whatsapp"),
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusCreated, map[string]any{"job": job, "request": request})
	h.publishJobActivity(r, tenantID, job.ID, "job.driver_status_request.created", "Driver status update request captured", map[string]any{
		"request_id":    request.ID,
		"requested_for": request.RequestedStatus,
		"driver_id":     request.DriverID,
		"driver_phone":  request.DriverPhone,
		"channel":       request.Channel,
	})
}

func (h *Handler) confirmDriverStatusRequest(w http.ResponseWriter, r *http.Request, jobID, requestID string) {
	if !allowMethods(w, r, http.MethodPost) {
		return
	}
	tenantID, ok := requireDispatcher(w, r)
	if !ok {
		return
	}
	confirmedBy := requestActor(r)
	job, request, err := h.jobLifecycleUseCase.ConfirmDriverStatusRequest(r.Context(), application.ConfirmDriverStatusRequestCommand{
		TenantID:    tenantID,
		JobID:       jobID,
		RequestID:   requestID,
		ConfirmedBy: confirmedBy,
	})
	if err != nil {
		writeBadRequestError(w, err)
		return
	}
	httpx.WriteOK(w, http.StatusOK, map[string]any{"job": job, "request": request})
	h.publishJobActivity(r, tenantID, job.ID, "job.driver_status_request.confirmed", "Driver status update request confirmed", map[string]any{
		"request_id":    request.ID,
		"confirmed_by":  confirmedBy,
		"requested_for": request.RequestedStatus,
		"status":        job.Status,
	})
}
