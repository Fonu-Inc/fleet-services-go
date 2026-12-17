package application

import (
	"context"
	"log/slog"
	"math"
	"time"
)

// PlaceKey is a trip end rounded to about 11 m, so trips from the same spot share one lookup.
type PlaceKey struct {
	LatE4 int32
	LngE4 int32
}

func PlaceKeyOf(lat, lng float64) PlaceKey {
	return PlaceKey{LatE4: int32(math.Round(lat * 1e4)), LngE4: int32(math.Round(lng * 1e4))}
}

func (k PlaceKey) Lat() float64 { return float64(k.LatE4) / 1e4 }
func (k PlaceKey) Lng() float64 { return float64(k.LngE4) / 1e4 }

type PlaceNameStore interface {
	// PlaceNames returns the names already found and queues every other key for the sweep.
	PlaceNames(ctx context.Context, keys []PlaceKey) (map[PlaceKey]string, error)
	ClaimPendingPlaces(ctx context.Context, limit int, lease time.Duration) ([]PlaceKey, error)
	// SavePlaces marks the keys looked up; an empty label means no named road or state there.
	SavePlaces(ctx context.Context, labels map[PlaceKey]string) error
	// PlacesFailed leaves the keys pending and retries them later, backing off with each failure.
	PlacesFailed(ctx context.Context, keys []PlaceKey) error
}

type PlaceLocator interface {
	// PlaceLabels returns one label per key, in order; "" where nothing is named.
	PlaceLabels(ctx context.Context, keys []PlaceKey) ([]string, error)
}

const (
	PlaceSweepBatch = 20
	placeSweepLease = 2 * time.Minute
)

// PlaceNameSweep names queued trip ends a batch at a time, so trip lists never wait on Valhalla.
type PlaceNameSweep struct {
	store   PlaceNameStore
	locator PlaceLocator
	log     *slog.Logger
}

func NewPlaceNameSweep(store PlaceNameStore, locator PlaceLocator, log *slog.Logger) *PlaceNameSweep {
	return &PlaceNameSweep{store: store, locator: locator, log: log}
}

// RunOnce names one batch and reports how many keys it claimed.
func (s *PlaceNameSweep) RunOnce(ctx context.Context) (int, error) {
	keys, err := s.store.ClaimPendingPlaces(ctx, PlaceSweepBatch, placeSweepLease)
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	labels, err := s.locator.PlaceLabels(ctx, keys)
	if err != nil || len(labels) != len(keys) {
		if failErr := s.store.PlacesFailed(ctx, keys); failErr != nil {
			return len(keys), failErr
		}
		return len(keys), err
	}
	found := make(map[PlaceKey]string, len(keys))
	for i, key := range keys {
		found[key] = labels[i]
	}
	return len(keys), s.store.SavePlaces(ctx, found)
}

// Run keeps sweeping while batches come back full and rests for idle between them otherwise.
func (s *PlaceNameSweep) Run(ctx context.Context, idle time.Duration) {
	for {
		n, err := s.RunOnce(ctx)
		if err != nil {
			s.log.Warn("place_name_sweep_failed", "error", err.Error(), "claimed", n)
		}
		wait := idle
		if err == nil && n == PlaceSweepBatch {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (u *VehicleTraceUseCase) WithPlaceNames(store PlaceNameStore, log *slog.Logger) *VehicleTraceUseCase {
	u.places = store
	u.log = log
	return u
}

// namePlaces fills each trip end with its stored name; a failure only leaves them unnamed.
func (u *VehicleTraceUseCase) namePlaces(ctx context.Context, trips []VehicleTrip) {
	if u.places == nil || len(trips) == 0 {
		return
	}
	seen := map[PlaceKey]bool{}
	keys := make([]PlaceKey, 0, 2*len(trips))
	for _, trip := range trips {
		for _, p := range []TripPlace{trip.Start, trip.End} {
			if key := PlaceKeyOf(p.Lat, p.Lng); !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	names, err := u.places.PlaceNames(ctx, keys)
	if err != nil {
		if u.log != nil {
			u.log.Warn("trip_place_names_failed", "error", err.Error())
		}
		return
	}
	for i := range trips {
		trips[i].Start.Place = placeName(names, trips[i].Start)
		trips[i].End.Place = placeName(names, trips[i].End)
	}
}

func placeName(names map[PlaceKey]string, p TripPlace) *string {
	if name, ok := names[PlaceKeyOf(p.Lat, p.Lng)]; ok && name != "" {
		return &name
	}
	return nil
}
