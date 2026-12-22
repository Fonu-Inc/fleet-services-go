package application

import (
	"context"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type SMSDeliveryReceipt struct {
	ID          string
	Status      string
	ErrorReason string
}

type HandleSMSDeliveryReceiptUseCase struct {
	outbox         OutboxRepository
	deliveryLog    DeliveryLogRepository
	eventPublisher DeliveryEventPublisher
	clock          Clock
	idGenerator    IDGenerator
	usage          MessageUsagePublisher
}

func NewHandleSMSDeliveryReceiptUseCase(
	outbox OutboxRepository,
	deliveryLog DeliveryLogRepository,
	eventPublisher DeliveryEventPublisher,
	clock Clock,
	idGenerator IDGenerator,
) *HandleSMSDeliveryReceiptUseCase {
	return &HandleSMSDeliveryReceiptUseCase{
		outbox:         outbox,
		deliveryLog:    deliveryLog,
		eventPublisher: eventPublisher,
		clock:          clock,
		idGenerator:    idGenerator,
	}
}

func (u *HandleSMSDeliveryReceiptUseCase) WithUsagePublisher(usage MessageUsagePublisher) *HandleSMSDeliveryReceiptUseCase {
	u.usage = usage
	return u
}

func (u *HandleSMSDeliveryReceiptUseCase) Execute(ctx context.Context, receipt SMSDeliveryReceipt) (bool, error) {
	providerMessageID := strings.TrimSpace(receipt.ID)
	status, tracked := smsReceiptStatus(receipt.Status)
	if providerMessageID == "" || !tracked {
		return false, nil
	}

	failureReason := ""
	if status == domain.StatusFailed {
		failureReason = strings.TrimSpace(receipt.ErrorReason)
		if failureReason == "" {
			failureReason = strings.TrimSpace(receipt.Status)
		}
	}
	now := u.clock.Now()

	matched := false
	message, found := u.outbox.FindByProviderMessageID(providerMessageID)
	defer func() {
		if matched && u.usage != nil {
			tenant := ""
			if found {
				tenant = usageTenant(message.TenantID, "")
			}
			warnOnError("message_usage_outcome_publish_failed", u.usage.PublishMessageOutcome(ctx, domain.MessageUsageOutcome{
				Channel: "sms", Provider: "dotgo", Reference: providerMessageID, TenantID: tenant, Outcome: status, OccurredAt: now,
			}))
		}
	}()
	if found {
		matched = true
		// Receipts arrive out of order; a late "sent" must not move a delivered message backwards.
		if message.Status == domain.StatusDelivered && status != domain.StatusDelivered {
			return true, nil
		}
		message = message.MarkDeliveryStatus(status, now)
		if err := u.outbox.Save(message); err != nil {
			return matched, err
		}
		warnOnError("delivery_event_publish_failed", publishWebhookDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, now, message, failureReason))
	}

	if u.deliveryLog != nil {
		updated, err := u.deliveryLog.UpdateStatusByProviderMessageID(ctx, providerMessageID, status, failureReason, now)
		if err != nil {
			return matched, err
		}
		matched = matched || updated
	}
	return matched, nil
}

func smsReceiptStatus(status string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "sent":
		return domain.StatusSent, true
	case "delivered":
		return domain.StatusDelivered, true
	case "undelivered", "failed", "rejected":
		return domain.StatusFailed, true
	default:
		return "", false
	}
}
