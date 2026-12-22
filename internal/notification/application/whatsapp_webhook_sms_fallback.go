package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type jobInstructionFallbackContent struct {
	DriverName       string
	JobReference     string
	PickupLocation   string
	DeliveryLocation string
	CargoDescription string
	Priority         string
}

func (u *HandleWhatsAppWebhookUseCase) trySMSFallbackForFailedJobInstruction(ctx context.Context, outboxMessage domain.OutboxMessage, conversationMessage *domain.WhatsAppConversationMessage, receivedAt time.Time, failureReason string) error {
	if u.messageProvider == nil || conversationMessage == nil {
		return nil
	}
	if strings.TrimSpace(outboxMessage.Channel) != "whatsapp" || conversationMessage.Direction != domain.WhatsAppDirectionOutbound {
		return nil
	}

	payload := cloneAnyMap(conversationMessage.Payload)
	if fallbackAttempted(payload) {
		return nil
	}

	content, ok := parseJobInstructionFallbackContent(payload, outboxMessage.Content)
	if !ok {
		return nil
	}

	smsBody := buildJobInstructionSMSBody(content)
	smsOutbox, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:        u.idGenerator.New("msg"),
		TenantID:  outboxMessage.TenantID,
		Channel:   "sms",
		Recipient: outboxMessage.Recipient,
		Content:   smsBody,
		Status:    domain.StatusQueued,
		Retries:   0,
		CreatedAt: receivedAt.UTC(),
		UpdatedAt: receivedAt.UTC(),
	})
	if err != nil {
		return err
	}
	if err := u.outboxRepository.Save(smsOutbox); err != nil {
		return err
	}

	var sent domain.MessageSendResult
	sendErr := chargeOutboxMessage(ctx, u.charger, smsOutbox)
	if sendErr != nil {
		sendErr = fmt.Errorf("usage charge failed: %w", sendErr)
	} else {
		usageCtx := domain.WithMessageUsage(ctx, domain.MessageUsage{
			Purpose: "whatsapp_sms_fallback", TenantID: usageTenant(outboxMessage.TenantID, ""), MessageID: smsOutbox.ID,
		})
		sent, sendErr = sendViaProvider(usageCtx, u.messageProvider, outboxMessage.TenantID, "sms", outboxMessage.Recipient, smsBody)
	}
	if sendErr != nil {
		smsOutbox = smsOutbox.MarkFailed(receivedAt)
	} else {
		smsOutbox = smsOutbox.MarkSent(sent.Status, sent.ProviderMessageID, receivedAt)
	}
	if err := u.outboxRepository.Save(smsOutbox); err != nil {
		return err
	}
	warnOnError("delivery_event_publish_failed", publishNotificationDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, fixedClock{at: receivedAt}, smsOutbox, sendErr))

	conversationMessage.Payload = mergeAnyMap(payload, map[string]any{
		"sms_fallback_attempted":    true,
		"sms_fallback_status":       smsOutbox.Status,
		"sms_fallback_message_id":   smsOutbox.ID,
		"sms_fallback_attempted_at": receivedAt.UTC().Format(time.RFC3339),
		"sms_fallback_error":        firstNonEmpty(errorText(sendErr), failureReason),
	})
	conversationMessage.UpdatedAt = receivedAt.UTC()
	_, err = u.repository.SaveMessage(ctx, *conversationMessage)
	return err
}

func fallbackAttempted(payload map[string]any) bool {
	attempted, ok := payload["sms_fallback_attempted"].(bool)
	return ok && attempted
}

func parseJobInstructionFallbackContent(payload map[string]any, rawContent string) (jobInstructionFallbackContent, bool) {
	if parsed, ok := jobInstructionContentFromMap(payload); ok {
		return parsed, true
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawContent)), &decoded); err == nil {
		return jobInstructionContentFromMap(decoded)
	}
	return jobInstructionFallbackContent{}, false
}

func jobInstructionContentFromMap(payload map[string]any) (jobInstructionFallbackContent, bool) {
	if len(payload) == 0 {
		return jobInstructionFallbackContent{}, false
	}
	kind := strings.TrimSpace(stringValue(payload["kind"]))
	if kind != "" && kind != "job_instruction" {
		return jobInstructionFallbackContent{}, false
	}

	content := jobInstructionFallbackContent{
		DriverName:       strings.TrimSpace(stringValue(payload["driver_name"])),
		JobReference:     strings.TrimSpace(stringValue(payload["job_reference"])),
		PickupLocation:   strings.TrimSpace(stringValue(payload["pickup_location"])),
		DeliveryLocation: strings.TrimSpace(stringValue(payload["delivery_location"])),
		CargoDescription: strings.TrimSpace(stringValue(payload["cargo_description"])),
		Priority:         strings.TrimSpace(stringValue(payload["priority"])),
	}
	if content.JobReference == "" || content.PickupLocation == "" || content.DeliveryLocation == "" || content.CargoDescription == "" || content.Priority == "" {
		return jobInstructionFallbackContent{}, false
	}
	return content, true
}

func buildJobInstructionSMSBody(content jobInstructionFallbackContent) string {
	parts := []string{
		"Truckmoov job assignment.",
		fmt.Sprintf("Ref: %s.", content.JobReference),
		fmt.Sprintf("Pickup: %s.", content.PickupLocation),
		fmt.Sprintf("Delivery: %s.", content.DeliveryLocation),
		fmt.Sprintf("Cargo: %s.", content.CargoDescription),
		fmt.Sprintf("Priority: %s.", content.Priority),
	}
	if strings.TrimSpace(content.DriverName) != "" {
		parts = append([]string{"Truckmoov job assignment.", fmt.Sprintf("Driver %s.", content.DriverName)}, parts[1:]...)
	}
	return strings.Join(parts, " ")
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

type fixedClock struct {
	at time.Time
}

func (f fixedClock) Now() time.Time {
	return f.at
}
