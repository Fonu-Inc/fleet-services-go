package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

var (
	ErrMessageNotFound     = errors.New("message not found")
	ErrMessageNotRetryable = errors.New("only a failed message can be retried")
)

type RetryMessageUseCase struct {
	repository     OutboxRepository
	provider       MessageProvider
	eventPublisher DeliveryEventPublisher
	usageCharger   UsageCharger
	clock          Clock
	idGenerator    IDGenerator
}

func NewRetryMessageUseCase(
	repository OutboxRepository,
	provider MessageProvider,
	eventPublisher DeliveryEventPublisher,
	clock Clock,
	idGenerator IDGenerator,
) *RetryMessageUseCase {
	return &RetryMessageUseCase{
		repository:     repository,
		provider:       provider,
		eventPublisher: eventPublisher,
		clock:          clock,
		idGenerator:    idGenerator,
	}
}

func (u *RetryMessageUseCase) WithCharger(charger UsageCharger) *RetryMessageUseCase {
	u.usageCharger = charger
	return u
}

func (u *RetryMessageUseCase) Execute(ctx context.Context, tenantID, id string) (domain.OutboxMessage, error) {
	message, ok := u.repository.FindByTenantAndID(tenantID, id)
	if !ok {
		return domain.OutboxMessage{}, ErrMessageNotFound
	}
	if message.Status != domain.StatusFailed || message.Masked {
		return domain.OutboxMessage{}, ErrMessageNotRetryable
	}
	if err := chargeOutboxMessage(ctx, u.usageCharger, message); err != nil {
		return message, fmt.Errorf("usage charge failed: %w", err)
	}

	retryCtx := domain.WithMessageUsage(domain.WithContentType(ctx, message.ContentType), domain.MessageUsage{
		Purpose: "retry", TenantID: usageTenant(message.TenantID, ""), MessageID: message.ID, Retry: true,
	})
	sent, sendErr := sendViaProvider(retryCtx, u.provider, message.TenantID, message.Channel, message.Recipient, message.Content)
	if sendErr != nil {
		message = message.MarkFailed(u.clock.Now())
	} else {
		message = message.MarkRetry(sent.Status, sent.ProviderMessageID, u.clock.Now())
	}

	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save retried outbox message: %w", err)
	}

	warnOnError("delivery_event_publish_failed", u.publishDeliveryEvent(ctx, message, sendErr))

	return message, sendErr
}

func (u *RetryMessageUseCase) publishDeliveryEvent(
	ctx context.Context,
	message domain.OutboxMessage,
	sendErr error,
) error {
	event, err := domain.NewMessageDeliveryUpdated(domain.MessageDeliveryUpdated{
		EventID:    u.idGenerator.New("evt"),
		OccurredAt: u.clock.Now(),
		TenantID:   message.TenantID,
		MessageID:  message.ID,
		Channel:    message.Channel,
		Status:     message.Status,
	})
	if err != nil {
		return err
	}
	if sendErr != nil {
		event.ErrorText = sendErr.Error()
	}

	return u.eventPublisher.PublishDeliveryUpdated(ctx, event)
}
