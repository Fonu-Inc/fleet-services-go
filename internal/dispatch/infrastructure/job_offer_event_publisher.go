package infrastructure

import (
	"context"
	"fmt"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
	"github.com/truckmoov/services-go/pkg/clock"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/ids"
)

// Only connected browsers hear these; there is no mobile push.
type JobOfferEventPublisher struct {
	bus eventbus.EventBus
}

func NewJobOfferEventPublisher(bus eventbus.EventBus) *JobOfferEventPublisher {
	return &JobOfferEventPublisher{bus: bus}
}

func (p *JobOfferEventPublisher) PublishOfferCreated(ctx context.Context, offer domain.JobOffer) error {
	return p.publish(ctx, offer.TargetTenantID, "job.offer.created", offer)
}

func (p *JobOfferEventPublisher) PublishOfferResponded(ctx context.Context, offer domain.JobOffer) error {
	// The offering tenant decides whether to offer the job elsewhere next.
	return p.publish(ctx, offer.OfferingTenantID, "job.offer.responded", offer)
}

func (p *JobOfferEventPublisher) publish(ctx context.Context, tenantID, eventType string, offer domain.JobOffer) error {
	subject := fmt.Sprintf("tm.%s.%s", tenantID, eventType)
	return p.bus.Publish(ctx, subject, eventbus.EventEnvelope{
		ID:         ids.New("evt"),
		Type:       eventType,
		Version:    1,
		OccurredAt: clock.System{}.Now(),
		TenantID:   tenantID,
		Data: map[string]any{
			"offer_id":           offer.ID,
			"job_id":             offer.JobID,
			"offering_tenant_id": offer.OfferingTenantID,
			"target_tenant_id":   offer.TargetTenantID,
			"status":             offer.Status,
			"offered_rate_ngn":   offer.OfferedRateNgn,
			"expires_at":         offer.ExpiresAt,
		},
	})
}
