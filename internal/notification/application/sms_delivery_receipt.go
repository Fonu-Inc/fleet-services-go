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
		if publishErr := publishWebhookDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, now, message, failureReason); publishErr != nil {
			_ = publishErr
		}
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
