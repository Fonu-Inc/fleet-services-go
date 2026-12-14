package application

import (
	"context"
	"log/slog"

	"github.com/truckmoov/services-go/internal/dispatch/domain"
)

// ListAggregatorActivityUseCase serves the Live Network Activity feed.
type ListAggregatorActivityUseCase struct {
	activity AggregatorActivityRepository
}

func NewListAggregatorActivityUseCase(activity AggregatorActivityRepository) *ListAggregatorActivityUseCase {
	return &ListAggregatorActivityUseCase{activity: activity}
}

const defaultAggregatorActivityLimit = 50

func (u *ListAggregatorActivityUseCase) Execute(ctx context.Context, aggregatorTenantID string) ([]domain.AggregatorActivityEntry, error) {
	return u.activity.ListByAggregator(ctx, aggregatorTenantID, defaultAggregatorActivityLimit)
}

func recordActivity(ctx context.Context, activity AggregatorActivityRepository, idGen IDGenerator, params domain.AggregatorActivityEntry) {
	if activity == nil {
		return
	}
	params.ID = "act-" + idGen.New()
	entry, err := domain.NewAggregatorActivityEntry(params)
	if err == nil {
		err = activity.Append(ctx, entry)
	}
	if err != nil {
		slog.WarnContext(ctx, "aggregator_activity_append_failed", "type", params.Type, "error", err)
	}
}
