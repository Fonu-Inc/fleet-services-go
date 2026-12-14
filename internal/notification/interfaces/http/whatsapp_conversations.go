package notificationhttp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

type activityPublisher interface {
	Publish(ctx context.Context, command activitylog.PublishCommand) error
}

type sendWhatsAppTextMessageRequest struct {
	To        string `json:"to,omitempty"`
	Recipient string `json:"recipient,omitempty"`
	Message   string `json:"message,omitempty"`
	Content   string `json:"content,omitempty"`
}

type sendWhatsAppMediaMessageRequest struct {
	To           string `json:"to,omitempty"`
	Recipient    string `json:"recipient,omitempty"`
	MediaType    string `json:"media_type,omitempty"`
	MediaTypeAlt string `json:"mediaType,omitempty"`
	MediaID      string `json:"media_id,omitempty"`
	MediaIDAlt   string `json:"mediaId,omitempty"`
	Link         string `json:"link,omitempty"`
	MediaLink    string `json:"media_link,omitempty"`
	MediaLinkAlt string `json:"mediaLink,omitempty"`
	Caption      string `json:"caption,omitempty"`
	Filename     string `json:"filename,omitempty"`
}

type whatsAppConversationResponse struct {
	ID                     string     `json:"id"`
	TenantID               string     `json:"tenant_id"`
	DriverPhone            string     `json:"driver_phone"`
	DriverName             string     `json:"driver_name,omitempty"`
	LastInboundMessageAt   *time.Time `json:"last_inbound_message_at,omitempty"`
	LastOutboundMessageAt  *time.Time `json:"last_outbound_message_at,omitempty"`
	LastTemplateSentAt     *time.Time `json:"last_template_sent_at,omitempty"`
	WindowExpiresAt        *time.Time `json:"window_expires_at,omitempty"`
	WindowRemainingSeconds int64      `json:"window_remaining_seconds"`
	WindowRemainingHours   float64    `json:"window_remaining_hours"`
	IsLocked               bool       `json:"is_locked"`
	LastMessageAt          *time.Time `json:"last_message_at,omitempty"`
	LastMessagePreview     string     `json:"last_message_preview,omitempty"`
	LastMessageDirection   string     `json:"last_message_direction,omitempty"`
	LastMessageType        string     `json:"last_message_type,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type whatsAppConversationMessagesPayload struct {
	Conversation whatsAppConversationResponse         `json:"conversation"`
	Messages     []domain.WhatsAppConversationMessage `json:"messages"`
}

type whatsAppConversationSendPayload struct {
	OutboxMessage domain.OutboxMessage               `json:"outbox_message"`
	Conversation  whatsAppConversationResponse       `json:"conversation"`
	Message       domain.WhatsAppConversationMessage `json:"message"`
}

func (h *Handler) listWhatsAppConversations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	conversations, err := h.listWhatsAppConversationsUseCase.Execute(r.Context(), application.ListWhatsAppConversationsQuery{
		TenantID: tenantID,
		Query:    strings.TrimSpace(r.URL.Query().Get("query")),
		State:    strings.TrimSpace(r.URL.Query().Get("state")),
	})
	if err != nil {
		httpx.WriteError(w, http.StatusBadGateway, err.Error())
		return
	}

	now := h.clock.Now()
	response := make([]whatsAppConversationResponse, 0, len(conversations))
	for _, conversation := range conversations {
		response = append(response, buildWhatsAppConversationResponse(conversation, now))
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", response)
}

func (h *Handler) whatsAppConversationByPath(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/notify/whatsapp/conversations/"), "/")
	if trimmed == "" {
		httpx.WriteError(w, http.StatusNotFound, "not found")
		return
	}

	parts := strings.Split(trimmed, "/")
	if len(parts) == 1 {
		h.getWhatsAppConversation(w, r, parts[0])
		return
	}
	if len(parts) == 2 && strings.EqualFold(parts[1], "messages") {
		h.listWhatsAppConversationMessages(w, r, parts[0])
		return
	}

	httpx.WriteError(w, http.StatusNotFound, "not found")
}

func (h *Handler) getWhatsAppConversation(w http.ResponseWriter, r *http.Request, conversationID string) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	conversation, err := h.getWhatsAppConversationUseCase.Execute(r.Context(), application.GetWhatsAppConversationQuery{
		TenantID:       tenantID,
		ConversationID: strings.TrimSpace(conversationID),
	})
	if err != nil {
		httpx.WriteError(w, whatsAppConversationErrorStatus(err), err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", buildWhatsAppConversationResponse(conversation, h.clock.Now()))
}

func (h *Handler) listWhatsAppConversationMessages(w http.ResponseWriter, r *http.Request, conversationID string) {
	if r.Method != http.MethodGet {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	conversation, messages, err := h.listWhatsAppConversationMessagesUseCase.Execute(r.Context(), application.ListWhatsAppConversationMessagesQuery{
		TenantID:       tenantID,
		ConversationID: strings.TrimSpace(conversationID),
	})
	if err != nil {
		httpx.WriteError(w, whatsAppConversationErrorStatus(err), err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", whatsAppConversationMessagesPayload{
		Conversation: buildWhatsAppConversationResponse(conversation, h.clock.Now()),
		Messages:     messages,
	})
}

func (h *Handler) sendWhatsAppTextMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	var req sendWhatsAppTextMessageRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	outboxMessage, conversation, message, err := h.sendWhatsAppTextMessageUseCase.Execute(r.Context(), application.SendWhatsAppTextMessageCommand{
		TenantID:  tenantID,
		Recipient: firstNonEmpty(req.To, req.Recipient),
		Message:   firstNonEmpty(req.Message, req.Content),
	})
	if err != nil {
		httpx.WriteError(w, whatsAppConversationErrorStatus(err), err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", whatsAppConversationSendPayload{
		OutboxMessage: outboxMessage,
		Conversation:  buildWhatsAppConversationResponse(conversation, h.clock.Now()),
		Message:       message,
	})
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.message.sent",
		EntityType: "message",
		EntityID:   outboxMessage.ID,
		Summary:    "WhatsApp text message sent to driver",
		Metadata: map[string]any{
			"conversation_id": conversation.ID,
			"recipient":       firstNonEmpty(req.To, req.Recipient),
			"status":          outboxMessage.Status,
		},
	})
}

func (h *Handler) sendWhatsAppMediaMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	tenantID, authStatus, ok := authenticatedDispatcherTenantID(r)
	if !ok {
		httpx.WriteError(w, authStatus, notificationAuthMessage(authStatus))
		return
	}

	var req sendWhatsAppMediaMessageRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	outboxMessage, conversation, message, err := h.sendWhatsAppMediaMessageUseCase.Execute(r.Context(), application.SendWhatsAppMediaMessageCommand{
		TenantID:  tenantID,
		Recipient: firstNonEmpty(req.To, req.Recipient),
		MediaType: firstNonEmpty(req.MediaType, req.MediaTypeAlt),
		MediaID:   firstNonEmpty(req.MediaID, req.MediaIDAlt),
		MediaLink: firstNonEmpty(req.Link, req.MediaLink, req.MediaLinkAlt),
		Caption:   req.Caption,
		Filename:  req.Filename,
	})
	if err != nil {
		httpx.WriteError(w, whatsAppConversationErrorStatus(err), err.Error())
		return
	}

	httpx.WriteSuccess(w, http.StatusOK, "success", whatsAppConversationSendPayload{
		OutboxMessage: outboxMessage,
		Conversation:  buildWhatsAppConversationResponse(conversation, h.clock.Now()),
		Message:       message,
	})
	h.publishActivity(r, activitylog.PublishCommand{
		TenantID:   tenantID,
		Service:    "notification",
		Action:     "whatsapp.media_message.sent",
		EntityType: "message",
		EntityID:   outboxMessage.ID,
		Summary:    "WhatsApp media message sent to driver",
		Metadata: map[string]any{
			"conversation_id": conversation.ID,
			"recipient":       firstNonEmpty(req.To, req.Recipient),
			"media_type":      firstNonEmpty(req.MediaType, req.MediaTypeAlt),
			"status":          outboxMessage.Status,
		},
	})
}

func (h *Handler) publishActivity(r *http.Request, command activitylog.PublishCommand) {
	if h.activityPublisher == nil {
		return
	}

	if claims, ok := httpx.ClaimsFromRequest(r); ok && claims != nil {
		if command.ActorID == "" {
			command.ActorID = firstNonEmpty(strings.TrimSpace(claims.Subject), strings.TrimSpace(claims.Email))
		}
		if command.ActorRole == "" {
			command.ActorRole = strings.TrimSpace(claims.Role)
		}
	}

	if command.OccurredAt.IsZero() {
		command.OccurredAt = h.clock.Now()
	}

	if err := h.activityPublisher.Publish(r.Context(), command); err != nil {
		slog.Default().Warn("activity_publish_failed", "error", err)
	}
}

func buildWhatsAppConversationResponse(conversation domain.WhatsAppConversation, now time.Time) whatsAppConversationResponse {
	return whatsAppConversationResponse{
		ID:                     conversation.ID,
		TenantID:               conversation.TenantID,
		DriverPhone:            conversation.DriverPhone,
		DriverName:             conversation.DriverName,
		LastInboundMessageAt:   conversation.LastInboundMessageAt,
		LastOutboundMessageAt:  conversation.LastOutboundMessageAt,
		LastTemplateSentAt:     conversation.LastTemplateSentAt,
		WindowExpiresAt:        conversation.WindowExpiresAt,
		WindowRemainingSeconds: conversation.WindowRemainingSeconds(now),
		WindowRemainingHours:   conversation.WindowRemainingHours(now),
		IsLocked:               conversation.IsLocked(now),
		LastMessageAt:          conversation.LastMessageAt,
		LastMessagePreview:     conversation.LastMessagePreview,
		LastMessageDirection:   conversation.LastMessageDirection,
		LastMessageType:        conversation.LastMessageType,
		CreatedAt:              conversation.CreatedAt,
		UpdatedAt:              conversation.UpdatedAt,
	}
}

func whatsAppConversationErrorStatus(err error) int {
	switch {
	case errors.Is(err, application.ErrWhatsAppConversationNotFound):
		return http.StatusNotFound
	case errors.Is(err, application.ErrWhatsAppConversationLocked):
		return http.StatusConflict
	case errors.Is(err, application.ErrWhatsAppConversationIDRequired),
		errors.Is(err, application.ErrWhatsAppMessageRequired),
		errors.Is(err, application.ErrWhatsAppMediaTypeRequired),
		errors.Is(err, application.ErrWhatsAppMediaTypeUnsupported),
		errors.Is(err, application.ErrWhatsAppMediaValueRequired),
		errors.Is(err, application.ErrOtherTemplateRecipientRequired):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
