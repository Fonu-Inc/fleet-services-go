package infrastructure

import (
	"context"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

var _ application.SMSUsagePublisher = (*SMSUsageEventPublisher)(nil)

// Auth turns these into platform_usage_events rows.
type SMSUsageEventPublisher struct {
	bus eventbus.EventBus
	ids application.IDGenerator
}

func NewSMSUsageEventPublisher(bus eventbus.EventBus, ids application.IDGenerator) *SMSUsageEventPublisher {
	return &SMSUsageEventPublisher{bus: bus, ids: ids}
}

func (p *SMSUsageEventPublisher) PublishSMSUsage(ctx context.Context, usage domain.SMSUsageRecorded) error {
	tenant := envelopeTenant(usage.TenantID)
	return p.bus.Publish(ctx, "tm."+tenant+".message.usage.recorded", eventbus.EventEnvelope{
		ID:         p.ids.New("evt"),
		Type:       "message.usage.recorded",
		Version:    1,
		OccurredAt: usage.OccurredAt,
		TenantID:   tenant,
		Data: map[string]any{
			"kind":                 "sms",
			"provider":             "dotgo",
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
		},
	})
}

func (p *SMSUsageEventPublisher) PublishSMSOutcome(ctx context.Context, outcome domain.SMSUsageOutcome) error {
	tenant := envelopeTenant(outcome.TenantID)
	return p.bus.Publish(ctx, "tm."+tenant+".message.usage.outcome", eventbus.EventEnvelope{
		ID:         p.ids.New("evt"),
		Type:       "message.usage.outcome",
		Version:    1,
		OccurredAt: outcome.OccurredAt.UTC(),
		TenantID:   tenant,
		Data: map[string]any{
			"kind":               "sms",
			"provider":           "dotgo",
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
