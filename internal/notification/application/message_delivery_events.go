package application

import (
	"context"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

func publishNotificationDeliveryEvent(ctx context.Context, eventPublisher DeliveryEventPublisher, idGenerator IDGenerator, clock Clock, message domain.OutboxMessage, sendErr error) error {
	event, err := domain.NewMessageDeliveryUpdated(domain.MessageDeliveryUpdated{
		EventID:    idGenerator.New("evt"),
		OccurredAt: clock.Now(),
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
	return eventPublisher.PublishDeliveryUpdated(ctx, event)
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
