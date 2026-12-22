package infrastructure

import (
	"context"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

var _ application.MessageUsagePublisher = (*MessageUsageEventPublisher)(nil)

// Auth turns these into platform_usage_events rows.
type MessageUsageEventPublisher struct {
	bus eventbus.EventBus
	ids application.IDGenerator
}

func NewMessageUsageEventPublisher(bus eventbus.EventBus, ids application.IDGenerator) *MessageUsageEventPublisher {
	return &MessageUsageEventPublisher{bus: bus, ids: ids}
}

func (p *MessageUsageEventPublisher) PublishMessageUsage(ctx context.Context, usage domain.MessageUsageRecorded) error {
	tenant := envelopeTenant(usage.TenantID)
	return p.bus.Publish(ctx, "tm."+tenant+".message.usage.recorded", eventbus.EventEnvelope{
		ID:         p.ids.New("evt"),
		Type:       "message.usage.recorded",
		Version:    1,
		OccurredAt: usage.OccurredAt,
		TenantID:   tenant,
		Data: map[string]any{
			"kind":                 usage.Channel,
			"provider":             usage.Provider,
			"provider_reference":   usage.Reference,
			"provider_response_id": usage.ProviderResponseID,
			"message_id":           usage.MessageID,
			"tenant_id":            usage.TenantID,
			"purpose":              usage.Purpose,
			"subject_type":         usage.SubjectType,
			"subject_id":           usage.SubjectID,
			"units":                usage.Parts,
			"recipient_network":    usage.RecipientNetwork,
			"outcome":              usage.Outcome,
			"is_retry":             usage.Retry,
			"actor_id":             usage.ActorID,
			"message_type":         usage.MessageType,
			"template_name":        usage.TemplateName,
		},
	})
}

func (p *MessageUsageEventPublisher) PublishMessageOutcome(ctx context.Context, outcome domain.MessageUsageOutcome) error {
	tenant := envelopeTenant(outcome.TenantID)
	return p.bus.Publish(ctx, "tm."+tenant+".message.usage.outcome", eventbus.EventEnvelope{
		ID:         p.ids.New("evt"),
		Type:       "message.usage.outcome",
		Version:    1,
		OccurredAt: outcome.OccurredAt.UTC(),
		TenantID:   tenant,
		Data: map[string]any{
			"kind":               outcome.Channel,
			"provider":           outcome.Provider,
			"provider_reference": outcome.Reference,
			"outcome":            outcome.Outcome,
		},
	})
}

func envelopeTenant(tenantID string) string {
	if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
		return tenantID
	}
	return identity.SystemTenantID
}

// publishUsage fills in what the caller put on the context; a failure is logged, never returned to the send.
func publishUsage(ctx context.Context, publisher application.MessageUsagePublisher, tenantID string, record domain.MessageUsageRecorded) {
	if publisher == nil {
		return
	}
	usage := domain.MessageUsageFrom(ctx)
	record.TenantID = strings.TrimSpace(usage.TenantID)
	if record.TenantID == "" {
		record.TenantID = strings.TrimSpace(tenantID)
	}
	record.Purpose = strings.TrimSpace(usage.Purpose)
	if record.Purpose == "" {
		record.Purpose = domain.NotificationTypeGeneric
	}
	record.MessageID, record.ActorID, record.Retry = usage.MessageID, usage.ActorID, usage.Retry
	record.SubjectType, record.SubjectID = usage.SubjectType, usage.SubjectID
	if err := publisher.PublishMessageUsage(ctx, record); err != nil {
		slog.Warn("message_usage_publish_failed", "channel", record.Channel, "reference", record.Reference, "error", err.Error())
	}
}
