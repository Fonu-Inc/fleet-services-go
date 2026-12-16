package notificationhttp

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const maxInternalSendBytes = 1 << 20

type internalSendRequest struct {
	Channel          string `json:"channel"`
	To               string `json:"to"`
	Subject          string `json:"subject"`
	Body             string `json:"body"`
	ContentType      string `json:"content_type"`
	NotificationType string `json:"notification_type"`
	OTP              string `json:"otp"`
	DedupeKey        string `json:"dedupe_key"`
	UsageTenantID    string `json:"usage_tenant_id"`
	SubjectType      string `json:"subject_type"`
	SubjectID        string `json:"subject_id"`
}

type internalSendResponse struct {
	MessageID         string `json:"message_id"`
	Status            string `json:"status"`
	ProviderMessageID string `json:"provider_message_id"`
}

func (h *Handler) WithInternalSend(useCase *application.InternalSendUseCase) *Handler {
	h.internalSendUseCase = useCase
	return h
}

// Auth only: a tenant must never send as the platform.
func (h *Handler) internalSend(w http.ResponseWriter, r *http.Request) {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || claims.Service != "auth" || h.internalSendUseCase == nil {
		httpx.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req internalSendRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInternalSendBytes)).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	result, err := h.internalSendUseCase.Execute(r.Context(), application.InternalSendCommand{
		Channel:          req.Channel,
		To:               req.To,
		Subject:          req.Subject,
		Body:             req.Body,
		ContentType:      req.ContentType,
		NotificationType: req.NotificationType,
		OTP:              req.OTP,
		DedupeKey:        req.DedupeKey,
		UsageTenantID:    req.UsageTenantID,
		SubjectType:      req.SubjectType,
		SubjectID:        req.SubjectID,
	})
	switch {
	case errors.Is(err, application.ErrInvalidInternalSend):
		httpx.WriteError(w, http.StatusBadRequest, "channel must be email or sms, and to and body are required")
	case errors.Is(err, domain.ErrProviderNotConfigured):
		httpx.WriteError(w, http.StatusServiceUnavailable, err.Error())
	case err != nil:
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
	default:
		httpx.WriteOK(w, http.StatusOK, internalSendResponse{
			MessageID:         result.MessageID,
			Status:            result.Status,
			ProviderMessageID: result.ProviderMessageID,
		})
	}
}
