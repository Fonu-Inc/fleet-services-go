package notificationhttp

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type createWhatsAppTemplateRequest struct {
	Name                   string           `json:"name"`
	TemplateType           string           `json:"template_type,omitempty"`
	TemplateTypeAlt        string           `json:"templateType,omitempty"`
	Header                 string           `json:"header,omitempty"`
	Body                   string           `json:"body,omitempty"`
	Language               string           `json:"language,omitempty"`
	Category               string           `json:"category,omitempty"`
	AllowCategoryChange    *bool            `json:"allow_category_change,omitempty"`
	AllowCategoryChangeAlt *bool            `json:"allowCategoryChange,omitempty"`
	ParameterFormat        string           `json:"parameter_format,omitempty"`
	ParameterFormatAlt     string           `json:"parameterFormat,omitempty"`
	Components             []map[string]any `json:"components,omitempty"`
}

type sendJobInstructionHeaderMediaRequest struct {
	Type     string `json:"type,omitempty"`
	Link     string `json:"link,omitempty"`
	ID       string `json:"id,omitempty"`
	Filename string `json:"filename,omitempty"`
}

type sendJobInstructionButtonParameterRequest struct {
	Index   int    `json:"index"`
	Type    string `json:"type,omitempty"`
	Text    string `json:"text,omitempty"`
	Payload string `json:"payload,omitempty"`
}

type sendOtherTemplateRequest struct {
	To                   string                                     `json:"to,omitempty"`
	Recipient            string                                     `json:"recipient,omitempty"`
	TemplateName         string                                     `json:"template_name,omitempty"`
	TemplateNameAlt      string                                     `json:"templateName,omitempty"`
	Language             string                                     `json:"language,omitempty"`
	Variables            map[string]string                          `json:"variables,omitempty"`
	TemplateVariables    map[string]string                          `json:"template_variables,omitempty"`
	TemplateVariablesAlt map[string]string                          `json:"templateVariables,omitempty"`
	HeaderMedia          *sendJobInstructionHeaderMediaRequest      `json:"header_media,omitempty"`
	HeaderMediaAlt       *sendJobInstructionHeaderMediaRequest      `json:"headerMedia,omitempty"`
	ButtonParameters     []sendJobInstructionButtonParameterRequest `json:"button_parameters,omitempty"`
	ButtonParametersAlt  []sendJobInstructionButtonParameterRequest `json:"buttonParameters,omitempty"`
}

type sendJobInstructionRequest struct {
	JobID               string                                     `json:"job_id,omitempty"`
	JobIDAlt            string                                     `json:"jobId,omitempty"`
	DriverID            string                                     `json:"driver_id,omitempty"`
	DriverIDAlt         string                                     `json:"driverId,omitempty"`
	To                  string                                     `json:"to,omitempty"`
	Recipient           string                                     `json:"recipient,omitempty"`
	TemplateName        string                                     `json:"template_name,omitempty"`
	TemplateNameAlt     string                                     `json:"templateName,omitempty"`
	Language            string                                     `json:"language,omitempty"`
	DriverName          string                                     `json:"driver_name,omitempty"`
	DriverNameAlt       string                                     `json:"driverName,omitempty"`
	JobReference        string                                     `json:"job_reference,omitempty"`
	JobReferenceAlt     string                                     `json:"jobReference,omitempty"`
	PickupLocation      string                                     `json:"pickup_location,omitempty"`
	PickupLocationAlt   string                                     `json:"pickupLocation,omitempty"`
	DeliveryLocation    string                                     `json:"delivery_location,omitempty"`
	DeliveryLocationAlt string                                     `json:"deliveryLocation,omitempty"`
	CargoDescription    string                                     `json:"cargo_description,omitempty"`
	CargoDescriptionAlt string                                     `json:"cargoDescription,omitempty"`
	Priority            string                                     `json:"priority,omitempty"`
	HeaderMedia         *sendJobInstructionHeaderMediaRequest      `json:"header_media,omitempty"`
	HeaderMediaAlt      *sendJobInstructionHeaderMediaRequest      `json:"headerMedia,omitempty"`
	ButtonParameters    []sendJobInstructionButtonParameterRequest `json:"button_parameters,omitempty"`
	ButtonParametersAlt []sendJobInstructionButtonParameterRequest `json:"buttonParameters,omitempty"`
}

func (h *Handler) createWhatsAppTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := authenticatedTenantID(r)
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	h.createWhatsAppTemplateFor(w, r, tenantID)
}

func (h *Handler) createWhatsAppTemplateFor(w http.ResponseWriter, r *http.Request, tenantID string) {
	var req createWhatsAppTemplateRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	template, err := h.createWhatsAppTemplateUseCase.Execute(r.Context(), application.CreateWhatsAppTemplateCommand{
		TenantID:            tenantID,
		TemplateType:        firstNonEmpty(req.TemplateType, req.TemplateTypeAlt),
		Name:                req.Name,
		Header:              req.Header,
		Body:                req.Body,
		Language:            req.Language,
		Category:            req.Category,
		AllowCategoryChange: firstNonNilBool(req.AllowCategoryChange, req.AllowCategoryChangeAlt),
		ParameterFormat:     firstNonEmpty(req.ParameterFormat, req.ParameterFormatAlt),
		Components:          req.Components,
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", template)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.template.created",
		EntityType: "whatsapp_template",
		EntityID:   firstNonEmpty(template.ID, req.Name),
		Summary:    "WhatsApp template submitted to Meta",
		Metadata: map[string]any{
			"name":          req.Name,
			"template_type": firstNonEmpty(req.TemplateType, req.TemplateTypeAlt),
			"status":        template.Status,
			"category":      template.Category,
		},
	})
}

func (h *Handler) getAllWhatsAppTemplates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := authenticatedTenantID(r)
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	h.listWhatsAppTemplatesFor(w, r, tenantID)
}

func (h *Handler) listWhatsAppTemplatesFor(w http.ResponseWriter, r *http.Request, tenantID string) {
	limit, after := parseTemplateListQuery(r)
	templates, err := h.listWhatsAppTemplatesUseCase.Execute(r.Context(), application.ListWhatsAppTemplatesQuery{TenantID: tenantID, Limit: limit, After: after})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", templates)
}

func (h *Handler) sendOtherTemplate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	var req sendOtherTemplateRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	message, err := h.sendOtherTemplateUseCase.Execute(r.Context(), application.SendOtherTemplateCommand{
		TenantID:         tenantID,
		Recipient:        firstNonEmpty(req.To, req.Recipient),
		TemplateName:     firstNonEmpty(req.TemplateName, req.TemplateNameAlt),
		Language:         req.Language,
		Variables:        normalizeOtherTemplateVariables(req.Variables, req.TemplateVariables, req.TemplateVariablesAlt),
		HeaderMedia:      normalizeJobInstructionHeaderMedia(firstNonNilHeaderMedia(req.HeaderMedia, req.HeaderMediaAlt)),
		ButtonParameters: normalizeJobInstructionButtonParameters(req.ButtonParameters, req.ButtonParametersAlt),
	})
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, application.ErrOtherTemplateTemplateNotFound):
			status = http.StatusNotFound
		case errors.Is(err, application.ErrOtherTemplateTemplateNotApproved),
			errors.Is(err, application.ErrOtherTemplateJobAssignmentNotAllowed),
			errors.Is(err, application.ErrOtherTemplateRecipientRequired),
			errors.Is(err, application.ErrOtherTemplateTemplateNameRequired),
			errors.Is(err, application.ErrOtherTemplateVariableRequired),
			errors.Is(err, application.ErrJobInstructionHeaderMediaRequired),
			errors.Is(err, application.ErrJobInstructionHeaderMediaTypeMismatch),
			errors.Is(err, application.ErrJobInstructionHeaderMediaValueRequired),
			errors.Is(err, application.ErrJobInstructionButtonParameterRequired),
			errors.Is(err, application.ErrJobInstructionButtonParameterValueNeeded):
			status = http.StatusBadRequest
		default:
			status = http.StatusBadGateway
		}
		httpx.WriteError(w, status, err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", message)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.template.sent",
		EntityType: "message",
		EntityID:   message.ID,
		Summary:    "WhatsApp template sent to driver",
		Metadata: map[string]any{
			"template_name": firstNonEmpty(req.TemplateName, req.TemplateNameAlt),
			"recipient":     firstNonEmpty(req.To, req.Recipient),
			"status":        message.Status,
		},
	})
}

func (h *Handler) sendJobInstruction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	var req sendJobInstructionRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	message, err := h.sendJobInstructionUseCase.Execute(r.Context(), application.SendJobInstructionCommand{
		TenantID:         tenantID,
		JobID:            firstNonEmpty(req.JobID, req.JobIDAlt),
		DriverID:         firstNonEmpty(req.DriverID, req.DriverIDAlt),
		Recipient:        firstNonEmpty(req.To, req.Recipient),
		TemplateName:     firstNonEmpty(req.TemplateName, req.TemplateNameAlt),
		Language:         req.Language,
		DriverName:       firstNonEmpty(req.DriverName, req.DriverNameAlt),
		JobReference:     firstNonEmpty(req.JobReference, req.JobReferenceAlt),
		PickupLocation:   firstNonEmpty(req.PickupLocation, req.PickupLocationAlt),
		DeliveryLocation: firstNonEmpty(req.DeliveryLocation, req.DeliveryLocationAlt),
		CargoDescription: firstNonEmpty(req.CargoDescription, req.CargoDescriptionAlt),
		Priority:         req.Priority,
		HeaderMedia:      normalizeJobInstructionHeaderMedia(firstNonNilHeaderMedia(req.HeaderMedia, req.HeaderMediaAlt)),
		ButtonParameters: normalizeJobInstructionButtonParameters(req.ButtonParameters, req.ButtonParametersAlt),
	})
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, application.ErrJobInstructionTemplateNotFound):
			status = http.StatusNotFound
		case errors.Is(err, application.ErrJobInstructionTemplateNotApproved),
			errors.Is(err, application.ErrJobInstructionTemplateNotCompatible),
			errors.Is(err, application.ErrJobInstructionRecipientRequired),
			errors.Is(err, application.ErrJobInstructionTemplateNameRequired),
			errors.Is(err, application.ErrJobInstructionDriverNameRequired),
			errors.Is(err, application.ErrJobInstructionReferenceRequired),
			errors.Is(err, application.ErrJobInstructionPickupLocationRequired),
			errors.Is(err, application.ErrJobInstructionDeliveryLocationRequired),
			errors.Is(err, application.ErrJobInstructionCargoDescriptionRequired),
			errors.Is(err, application.ErrJobInstructionPriorityRequired),
			errors.Is(err, application.ErrJobInstructionHeaderMediaRequired),
			errors.Is(err, application.ErrJobInstructionHeaderMediaTypeMismatch),
			errors.Is(err, application.ErrJobInstructionHeaderMediaValueRequired),
			errors.Is(err, application.ErrJobInstructionButtonParameterRequired),
			errors.Is(err, application.ErrJobInstructionButtonParameterValueNeeded):
			status = http.StatusBadRequest
		default:
			status = http.StatusBadGateway
		}
		httpx.WriteError(w, status, err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", message)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.job_instruction.sent",
		EntityType: "message",
		EntityID:   message.ID,
		Summary:    "WhatsApp job instruction sent to driver",
		Metadata: map[string]any{
			"job_id":        firstNonEmpty(req.JobID, req.JobIDAlt),
			"driver_id":     firstNonEmpty(req.DriverID, req.DriverIDAlt),
			"template_name": firstNonEmpty(req.TemplateName, req.TemplateNameAlt),
			"recipient":     firstNonEmpty(req.To, req.Recipient),
			"status":        message.Status,
		},
	})
}

func normalizeOtherTemplateVariables(values ...map[string]string) map[string]string {
	for _, value := range values {
		if len(value) == 0 {
			continue
		}
		normalized := make(map[string]string, len(value))
		for key, item := range value {
			trimmedKey := strings.TrimSpace(key)
			if trimmedKey == "" {
				continue
			}
			normalized[trimmedKey] = strings.TrimSpace(item)
		}
		if len(normalized) > 0 {
			return normalized
		}
	}
	return nil
}

func normalizeJobInstructionHeaderMedia(headerMedia *sendJobInstructionHeaderMediaRequest) *application.JobInstructionHeaderMedia {
	if headerMedia == nil {
		return nil
	}
	return &application.JobInstructionHeaderMedia{
		Type:     headerMedia.Type,
		Link:     headerMedia.Link,
		ID:       headerMedia.ID,
		Filename: headerMedia.Filename,
	}
}

func normalizeJobInstructionButtonParameters(primary, alternate []sendJobInstructionButtonParameterRequest) []application.JobInstructionButtonParameter {
	requests := primary
	if len(requests) == 0 {
		requests = alternate
	}
	if len(requests) == 0 {
		return nil
	}
	parameters := make([]application.JobInstructionButtonParameter, 0, len(requests))
	for _, request := range requests {
		parameters = append(parameters, application.JobInstructionButtonParameter{
			Index:   request.Index,
			Type:    request.Type,
			Text:    request.Text,
			Payload: request.Payload,
		})
	}
	return parameters
}

func firstNonNilBool(values ...*bool) *bool {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstNonNilHeaderMedia(values ...*sendJobInstructionHeaderMediaRequest) *sendJobInstructionHeaderMediaRequest {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}
