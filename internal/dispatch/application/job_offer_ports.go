package application

import (
	"context"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

type JobOfferRepository interface {
	EnsureSchema(ctx context.Context) error
	Create(ctx context.Context, offer domain.JobOffer) (domain.JobOffer, error)
	FindByID(ctx context.Context, offerID string) (domain.JobOffer, bool, error)
	List(ctx context.Context, query JobOfferQuery) ([]domain.JobOffer, int, error)
	CountPending(ctx context.Context, targetTenantID string) (int, error)
	HasPending(ctx context.Context, offeringTenantID, jobID, targetTenantID string) (bool, error)
	ListAccepted(ctx context.Context, offeringTenantID, targetTenantID string) ([]domain.JobOffer, error)
	FindExpiring(ctx context.Context, before time.Time, limit int) ([]domain.JobOffer, error)
	SaveExpired(ctx context.Context, offer domain.JobOffer) error
	Save(ctx context.Context, offer domain.JobOffer) error

	// Accept is one transaction: the offer accepted, its sibling offers withdrawn and the job moved to the carrier.
	Accept(ctx context.Context, offerID, targetTenantID, note string, now time.Time) (AcceptedOffer, error)
}

type AcceptedOffer struct {
	Offer domain.JobOffer
	Job   domain.Job
}

type JobOfferQuery struct {
	TenantID string
	Role     string
	Status   string
	Page     int
	Limit    int
}

type JobOfferEventPublisher interface {
	PublishOfferCreated(ctx context.Context, offer domain.JobOffer) error
	PublishOfferResponded(ctx context.Context, offer domain.JobOffer) error
}

type ActiveJobEntitlementsReader interface {
	// MaxActiveJobs returns nil for no cap: unlimited, not zero.
	MaxActiveJobs(ctx context.Context, tenantID string) (*int, error)
}
