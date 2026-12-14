package application

import (
	"context"
	"errors"
	"time"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

type AggregatorRelationshipRepository interface {
	EnsureSchema(ctx context.Context) error
	Create(ctx context.Context, relationship domain.AggregatorRelationship) (domain.AggregatorRelationship, error)
	FindByID(ctx context.Context, id string) (domain.AggregatorRelationship, bool, error)
	FindActiveBetween(ctx context.Context, aggregatorTenantID, operatorTenantID string) (domain.AggregatorRelationship, bool, error)
	ListByAggregator(ctx context.Context, aggregatorTenantID string) ([]domain.AggregatorRelationship, error)
	ListDistinctAggregatorTenants(ctx context.Context) ([]string, error)
	Save(ctx context.Context, relationship domain.AggregatorRelationship) error
}

type OperatorRatingRepository interface {
	EnsureSchema(ctx context.Context) error
	Create(ctx context.Context, rating domain.OperatorRating) (domain.OperatorRating, error)
	FindByJob(ctx context.Context, operatorTenantID, jobID string) (domain.OperatorRating, bool, error)
	// Zero ratings returns (0, 0, nil); a zero average must not be read as a bad rating.
	AverageForOperator(ctx context.Context, operatorTenantID string) (float64, int, error)
}

type SettlementRepository interface {
	EnsureSchema(ctx context.Context) error
	Create(ctx context.Context, settlement domain.Settlement) (domain.Settlement, error)
	FindByID(ctx context.Context, id string) (domain.Settlement, bool, error)
	FindForPeriod(ctx context.Context, aggregatorTenantID, operatorTenantID string, periodStart time.Time) (domain.Settlement, bool, error)
	ListByAggregator(ctx context.Context, aggregatorTenantID string, limit, offset int) ([]domain.Settlement, int, error)
	Save(ctx context.Context, settlement domain.Settlement) error
}

type AggregatorActivityRepository interface {
	EnsureSchema(ctx context.Context) error
	Append(ctx context.Context, entry domain.AggregatorActivityEntry) error
	ListByAggregator(ctx context.Context, aggregatorTenantID string, limit int) ([]domain.AggregatorActivityEntry, error)
}

type FleetCountsReader interface {
	TenantCounts(ctx context.Context, tenantID string) (vehicles, drivers int, err error)
}

type ComplianceStatusReader interface {
	Snapshot(ctx context.Context, tenantID string) (ComplianceSnapshot, error)
}

type ComplianceSnapshot struct {
	Total                 int
	Valid                 int
	ExpiringSoon          int
	Expired               int
	ComplianceRatePercent int
}

func offeredJobIfAny(jobs JobRepository, offer domain.JobOffer) (domain.Job, bool, error) {
	job, err := offeredJob(jobs, offer)
	if errors.Is(err, ErrJobNotFound) {
		return domain.Job{}, false, nil
	}
	return job, err == nil, err
}

func offeredJob(jobs JobRepository, offer domain.JobOffer) (domain.Job, error) {
	if offer.Status == domain.OfferStatusAccepted {
		return jobs.FindByTenantAndID(offer.TargetTenantID, offer.CarrierJob())
	}
	return jobs.FindByTenantAndID(offer.OfferingTenantID, offer.JobID)
}
