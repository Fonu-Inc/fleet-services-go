package application

import (
	"context"
	"strings"
	"time"
)

type TrackingQueryUseCase struct {
	latestReader  LatestLocationReader
	historyRepo   LocationHistoryRepository
	tracks        VehicleTracksReader
	defaultTenant string
}

// VehicleTracksReader reads several vehicles' recorded positions since a moment,
// oldest first, from the full telemetry history.
type VehicleTracksReader interface {
	VehicleTracks(ctx context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string][]TrackPoint, error)
}

// UseRecordedTracks makes VehicleHistorySince read the telemetry history
// instead of the capped live trail.
func (u *TrackingQueryUseCase) UseRecordedTracks(tracks VehicleTracksReader) {
	u.tracks = tracks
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

// VehicleHistorySince is each vehicle's trail observed at or after since,
// newest first. Without recorded tracks it falls back to the live trail, which
// keeps a capped number of points, so a busy tracker's trail can start later.
func (u *TrackingQueryUseCase) VehicleHistorySince(ctx context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string][]LatestLocation, error) {
	resolvedTenant := u.resolveTenant(tenantID)
	if u.tracks != nil {
		return u.recordedTrails(ctx, resolvedTenant, vehicleIDs, since)
	}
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

func (u *TrackingQueryUseCase) recordedTrails(ctx context.Context, tenantID string, vehicleIDs []string, since time.Time) (map[string][]LatestLocation, error) {
	clean := make([]string, 0, len(vehicleIDs))
	for _, id := range vehicleIDs {
		if id = strings.TrimSpace(id); id != "" {
			clean = append(clean, id)
		}
	}
	tracks, err := u.tracks.VehicleTracks(ctx, tenantID, clean, since)
	if err != nil {
		return nil, err
	}
	trails := make(map[string][]LatestLocation, len(clean))
	for _, id := range clean {
		points := tracks[id]
		trail := make([]LatestLocation, 0, len(points))
		for i := len(points) - 1; i >= 0; i-- {
			p := points[i]
			trail = append(trail, LatestLocation{
				TenantID:   tenantID,
				VehicleID:  id,
				Latitude:   p.Latitude,
				Longitude:  p.Longitude,
				ObservedAt: p.At,
				FixTimeRFC: p.At.UTC().Format(time.RFC3339),
			})
		}
		trails[id] = trail
	}
	return trails, nil
}
