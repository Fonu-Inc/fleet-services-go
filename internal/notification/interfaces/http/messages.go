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

type sendRequest struct {
	TenantID  string `json:"tenant_id"`
	Channel   string `json:"channel"`
	Recipient string `json:"recipient"`
	Content   string `json:"content"`
}

func (h *Handler) sendMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := authenticatedTenantID(r)
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	var req sendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	message, err := h.sendMessageUseCase.Execute(r.Context(), application.SendMessageCommand{
		TenantID:  tenantID,
		Channel:   req.Channel,
		Recipient: req.Recipient,
		Content:   req.Content,
	})

	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusAccepted, message)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "message.sent",
		EntityType: "message",
		EntityID:   message.ID,
		Summary:    "Notification queued for delivery",
		Metadata: map[string]any{
			"channel":   req.Channel,
			"recipient": req.Recipient,
			"status":    message.Status,
		},
	})
}

func (h *Handler) retryMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, ok := authenticatedTenantID(r)
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/notify/messages/retry/")
	if id == "" {
		httpx.WriteError(w, http.StatusBadRequest, "missing message id")
		return
	}

	message, err := h.retryMessageUseCase.Execute(r.Context(), tenantID, id)
	if err == application.ErrMessageNotFound {
		httpx.WriteError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, application.ErrMessageNotRetryable) {
		httpx.WriteError(w, http.StatusConflict, err.Error())
		return
	}

	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteOK(w, http.StatusOK, message)
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   message.TenantID,
		Service:    "notification",
		Action:     "message.retried",
		EntityType: "message",
		EntityID:   message.ID,
		Summary:    "Notification retry requested",
		Metadata: map[string]any{
			"channel":   message.Channel,
			"recipient": message.Recipient,
			"status":    message.Status,
		},
	})
}
