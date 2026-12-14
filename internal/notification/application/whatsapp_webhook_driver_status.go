package application

import (
	"context"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type driverStatusRequestContext struct {
	JobID     string
	DriverID  string
	Recipient string
}

func (u *HandleWhatsAppWebhookUseCase) recordDriverStatusRequestFromWebhook(ctx context.Context, conversation domain.WhatsAppConversation, message domain.WhatsAppConversationMessage, keyword, rawMessage, sourceContextMessageID string, receivedAt time.Time) (domain.WhatsAppConversationMessage, error) {
	payload := cloneAnyMap(message.Payload)
	payload["driver_status_keyword"] = keyword

	if u.driverStatusRequestSender == nil {
		payload["driver_status_request_recorded"] = false
		payload["driver_status_request_error"] = "driver status request sender is not configured"
		message.Payload = payload
		message.UpdatedAt = receivedAt.UTC()
		return u.repository.SaveMessage(ctx, message)
	}

	requestContext, ok, err := u.resolveDriverStatusRequestContext(ctx, conversation, sourceContextMessageID)
	if err != nil {
		payload["driver_status_request_recorded"] = false
		payload["driver_status_request_error"] = err.Error()
		message.Payload = payload
		message.UpdatedAt = receivedAt.UTC()
		return u.repository.SaveMessage(ctx, message)
	}
	if !ok {
		payload["driver_status_request_recorded"] = false
		payload["driver_status_request_error"] = "no job instruction context found for this reply"
		message.Payload = payload
		message.UpdatedAt = receivedAt.UTC()
		return u.repository.SaveMessage(ctx, message)
	}

	receipt, requestErr := u.driverStatusRequestSender.CreateDriverStatusRequest(ctx, CreateDriverStatusRequestFromWhatsAppCommand{
		TenantID:        conversation.TenantID,
		JobID:           requestContext.JobID,
		DriverID:        requestContext.DriverID,
		DriverPhone:     firstNonEmpty(requestContext.Recipient, message.FromPhone, conversation.DriverPhone),
		Keyword:         keyword,
		RawMessage:      rawMessage,
		SourceMessageID: message.ProviderMessageID,
		Channel:         "whatsapp",
	})
	if requestErr != nil {
		payload["driver_status_request_recorded"] = false
		payload["driver_status_request_error"] = requestErr.Error()
	} else {
		payload["driver_status_request_recorded"] = true
		payload["driver_status_request_id"] = receipt.RequestID
		payload["driver_status_requested"] = receipt.RequestedStatus
		payload["driver_status_request_job_id"] = requestContext.JobID
		payload["driver_status_request_driver_id"] = requestContext.DriverID
	}

	message.Payload = payload
	message.UpdatedAt = receivedAt.UTC()
	return u.repository.SaveMessage(ctx, message)
}

func (u *HandleWhatsAppWebhookUseCase) resolveDriverStatusRequestContext(ctx context.Context, conversation domain.WhatsAppConversation, sourceContextMessageID string) (driverStatusRequestContext, bool, error) {
	if strings.TrimSpace(sourceContextMessageID) != "" {
		originalMessage, ok, err := u.repository.FindMessageByProviderMessageID(ctx, strings.TrimSpace(sourceContextMessageID))
		if err != nil {
			return driverStatusRequestContext{}, false, err
		}
		if ok {
			if requestContext, contextOK := driverStatusRequestContextFromMessage(originalMessage, conversation); contextOK {
				return requestContext, true, nil
			}
		}
	}
	messages, err := u.repository.ListMessagesByConversation(ctx, conversation.TenantID, conversation.ID)
	if err != nil {
		return driverStatusRequestContext{}, false, err
	}
	for i := len(messages) - 1; i >= 0; i-- {
		candidate := messages[i]
		if requestContext, ok := driverStatusRequestContextFromMessage(candidate, conversation); ok {
			return requestContext, true, nil
		}
	}
	return driverStatusRequestContext{}, false, nil
}

func driverStatusRequestContextFromMessage(message domain.WhatsAppConversationMessage, conversation domain.WhatsAppConversation) (driverStatusRequestContext, bool) {
	if message.Direction != domain.WhatsAppDirectionOutbound || message.TenantID != conversation.TenantID {
		return driverStatusRequestContext{}, false
	}
	payload := cloneAnyMap(message.Payload)
	if strings.TrimSpace(stringValue(payload["kind"])) != "job_instruction" {
		return driverStatusRequestContext{}, false
	}
	jobID := strings.TrimSpace(stringValue(payload["job_id"]))
	driverID := strings.TrimSpace(stringValue(payload["driver_id"]))
	if jobID == "" || driverID == "" {
		return driverStatusRequestContext{}, false
	}
	return driverStatusRequestContext{
		JobID:     jobID,
		DriverID:  driverID,
		Recipient: firstNonEmpty(message.ToPhone, conversation.DriverPhone),
	}, true
}

func extractDriverStatusKeyword(message whatsAppWebhookMessage, preview string, payload map[string]any) (string, bool) {
	candidates := []string{
		strings.TrimSpace(preview),
		strings.TrimSpace(stringValue(payload["payload"])),
	}
	if message.Interactive != nil {
		if message.Interactive.ButtonReply != nil {
			candidates = append(candidates,
				strings.TrimSpace(message.Interactive.ButtonReply.ID),
				strings.TrimSpace(message.Interactive.ButtonReply.Title),
			)
		}
		if message.Interactive.ListReply != nil {
			candidates = append(candidates,
				strings.TrimSpace(message.Interactive.ListReply.ID),
				strings.TrimSpace(message.Interactive.ListReply.Title),
				strings.TrimSpace(message.Interactive.ListReply.Description),
			)
		}
	}

	for _, candidate := range candidates {
		switch normalizeDriverStatusKeyword(candidate) {
		case "ENROUTE":
			return "ENROUTE", true
		case "ARRIVED":
			return "ARRIVED", true
		case "LOADED":
			return "LOADED", true
		case "DELIVERED":
			return "DELIVERED", true
		}
	}
	return "", false
}

func messageContextID(message whatsAppWebhookMessage) string {
	if message.Context == nil {
		return ""
	}
	return strings.TrimSpace(message.Context.ID)
}

func normalizeDriverStatusKeyword(value string) string {
	normalized := strings.ToUpper(strings.TrimSpace(value))
	replacer := strings.NewReplacer(" ", "", "-", "", "_", "", ".", "", ",", "", ":", "", ";", "", "/", "")
	return replacer.Replace(normalized)
}
