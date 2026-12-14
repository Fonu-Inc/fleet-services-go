package application

import (
	"context"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

// Not normalizeWebhookDeliveryStatus: that folds read into delivered, campaigns report them separately.
func campaignRecipientState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "read":
		return domain.RecipientStateRead
	case "delivered":
		return domain.RecipientStateDelivered
	case "sent":
		return domain.RecipientStateSent
	case "failed", "undelivered":
		return domain.RecipientStateFailed
	default:
		return ""
	}
}

func (u *HandleWhatsAppWebhookUseCase) applyWebhookStatus(ctx context.Context, status whatsAppWebhookStatus) (int, error) {
	providerMessageID := strings.TrimSpace(status.ID)
	if providerMessageID == "" {
		return 0, nil
	}

	handled := false
	receivedAt := parseWebhookTimestamp(status.Timestamp, u.clock.Now())
	normalizedStatus := normalizeWebhookDeliveryStatus(status.Status)

	if u.campaignReceipts != nil {
		if state := campaignRecipientState(status.Status); state != "" {
			matched, err := u.campaignReceipts.Execute(ctx, providerMessageID, state, status.Status)
			if err != nil {
				return 0, err
			}
			if matched {
				handled = true
			}
		}
	}
	statusPayload := buildWebhookStatusPayload(status)

	var conversationMessage *domain.WhatsAppConversationMessage
	if existingMessage, ok, err := u.repository.FindMessageByProviderMessageID(ctx, providerMessageID); err != nil {
		return 0, err
	} else if ok {
		previousStatus := inboxStatus(existingMessage)
		existingMessage.Status = normalizedStatus
		if u.platform.Covers(existingMessage.TenantID) {
			existingMessage.Status = advancedStatus(previousStatus, platformReceiptStatus(status.Status))
			if existingMessage.Status == "failed" {
				statusPayload["error"] = errorPayload(platformFailureCode(status), "")
			}
		}
		existingMessage.Payload = mergeAnyMap(existingMessage.Payload, statusPayload)
		existingMessage.UpdatedAt = receivedAt.UTC()
		savedMessage, err := u.repository.SaveMessage(ctx, existingMessage)
		if err != nil {
			return 0, err
		}
		conversationMessage = &savedMessage
		handled = true
		if inboxStatus(savedMessage) != previousStatus {
			u.announceStatus(ctx, savedMessage)
		}
	}

	if outboxMessage, ok := u.outboxRepository.FindByProviderMessageID(providerMessageID); ok {
		outboxMessage = outboxMessage.MarkDeliveryStatus(normalizedStatus, receivedAt)
		if err := u.outboxRepository.Save(outboxMessage); err != nil {
			return 0, err
		}
		warnOnError("delivery_event_publish_failed", publishWebhookDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, receivedAt, outboxMessage, webhookStatusErrorText(status)))
		handled = true
		if normalizedStatus == domain.StatusFailed {
			warnOnError("whatsapp_sms_fallback_failed", u.trySMSFallbackForFailedJobInstruction(ctx, outboxMessage, conversationMessage, receivedAt, webhookStatusErrorText(status)))
		}
	}

	if handled {
		return 1, nil
	}
	return 0, nil
}

func (u *HandleWhatsAppWebhookUseCase) announceStatus(ctx context.Context, message domain.WhatsAppConversationMessage) {
	if !u.platform.Covers(message.TenantID) {
		return
	}
	u.platform.MessageStatus(ctx, message)
	if conversation, ok, err := u.repository.FindConversationByTenantAndID(ctx, message.TenantID, message.ConversationID); err == nil && ok {
		u.platform.ConversationUpdated(ctx, conversation)
	}
}

func platformReceiptStatus(raw string) string {
	switch status := strings.ToLower(strings.TrimSpace(raw)); status {
	case "undelivered":
		return "failed"
	default:
		return status
	}
}

func normalizeWebhookDeliveryStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "delivered", "read":
		return domain.StatusDelivered
	case "failed", "undelivered":
		return domain.StatusFailed
	case "sent":
		return domain.StatusSent
	default:
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" {
			return domain.StatusSent
		}
		return trimmed
	}
}

func buildWebhookStatusPayload(status whatsAppWebhookStatus) map[string]any {
	payload := map[string]any{
		"delivery_status": normalizeWebhookDeliveryStatus(status.Status),
		"recipient_id":    strings.TrimSpace(status.RecipientID),
	}
	if strings.TrimSpace(status.Status) != "" {
		payload["provider_status"] = strings.TrimSpace(status.Status)
	}
	if status.Conversation != nil {
		payload["conversation"] = map[string]any{
			"id": strings.TrimSpace(status.Conversation.ID),
		}
		if status.Conversation.Origin != nil && strings.TrimSpace(status.Conversation.Origin.Type) != "" {
			payload["conversation"].(map[string]any)["origin"] = map[string]any{
				"type": strings.TrimSpace(status.Conversation.Origin.Type),
			}
		}
	}
	if len(status.Pricing) > 0 {
		payload["pricing"] = cloneAnyMap(status.Pricing)
	}
	if len(status.Errors) > 0 {
		payload["errors"] = cloneAnySliceOfMaps(status.Errors)
	}
	return payload
}

func webhookStatusErrorText(status whatsAppWebhookStatus) string {
	parts := make([]string, 0, len(status.Errors))
	for _, item := range status.Errors {
		if message := strings.TrimSpace(stringValue(item["message"])); message != "" {
			parts = append(parts, message)
			continue
		}
		if title := strings.TrimSpace(stringValue(item["title"])); title != "" {
			parts = append(parts, title)
		}
	}
	return strings.Join(parts, "; ")
}

func publishWebhookDeliveryEvent(ctx context.Context, eventPublisher DeliveryEventPublisher, idGenerator IDGenerator, occurredAt time.Time, message domain.OutboxMessage, errorText string) error {
	event, err := domain.NewMessageDeliveryUpdated(domain.MessageDeliveryUpdated{
		EventID:    idGenerator.New("evt"),
		OccurredAt: occurredAt,
		TenantID:   message.TenantID,
		MessageID:  message.ID,
		Channel:    message.Channel,
		Status:     message.Status,
		ErrorText:  strings.TrimSpace(errorText),
	})
	if err != nil {
		return err
	}
	return eventPublisher.PublishDeliveryUpdated(ctx, event)
}
