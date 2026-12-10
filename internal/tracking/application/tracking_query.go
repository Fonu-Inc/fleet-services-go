package application

import (
	"context"
	"strings"
	"time"
)

type TrackingQueryUseCase struct {
	latestReader  LatestLocationReader
	historyRepo   LocationHistoryRepository
	defaultTenant string
}

func NewTrackingQueryUseCase(
	latestReader LatestLocationReader,
	historyRepo LocationHistoryRepository,
	defaultTenant string,
) *TrackingQueryUseCase {
	return &TrackingQueryUseCase{
		latestReader:  latestReader,
		historyRepo:   historyRepo,
		defaultTenant: defaultTenant,
	}
}

func (u *TrackingQueryUseCase) ListLatestLocations(_ context.Context, tenantID string) ([]LatestLocation, error) {
	resolvedTenant := u.resolveTenant(tenantID)
	locations, err := u.latestReader.List(resolvedTenant)
	if err != nil {
		return nil, err
	}
	return locations, nil
}

func (u *TrackingQueryUseCase) VehicleHistory(_ context.Context, tenantID, vehicleID string, limit int) ([]LatestLocation, error) {
	resolvedTenant := u.resolveTenant(tenantID)
	cleanVehicle := strings.TrimSpace(vehicleID)
	if cleanVehicle == "" {
		return []LatestLocation{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	history, err := u.historyRepo.History(resolvedTenant, cleanVehicle, limit)
	if err != nil {
		return nil, err
	}
	// Never nil, so the response is [] rather than null.
	if history == nil {
		history = []LatestLocation{}
	}
	return history, nil
}

// VehicleHistorySince is each vehicle's stored trail observed at or after
// since, newest first. The store keeps a capped number of points per vehicle,
// so a busy tracker's trail can start later than since.
func (u *TrackingQueryUseCase) VehicleHistorySince(_ context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string][]LatestLocation, error) {
	resolvedTenant := u.resolveTenant(tenantID)
	trails := make(map[string][]LatestLocation, len(vehicleIDs))
	for _, vehicleID := range vehicleIDs {
		cleanVehicle := strings.TrimSpace(vehicleID)
		if cleanVehicle == "" {
			continue
		}
		history, err := u.historyRepo.History(resolvedTenant, cleanVehicle, 0)
		if err != nil {
			return nil, err
		}
		trail := make([]LatestLocation, 0, len(history))
		for _, point := range history {
			if !point.ObservedAt.Before(since) {
				trail = append(trail, point)
			}
		}
		trails[cleanVehicle] = trail
	}
	return trails, nil
}

func (u *TrackingQueryUseCase) resolveTenant(tenantID string) string {
	if t := strings.TrimSpace(tenantID); t != "" {
		return t
	}
	return u.defaultTenant
}
