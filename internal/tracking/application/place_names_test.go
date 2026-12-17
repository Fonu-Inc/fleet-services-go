package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"
)

type memPlaces struct {
	names   map[PlaceKey]string
	queued  []PlaceKey
	saved   map[PlaceKey]string
	failed  []PlaceKey
	readErr error
}

func (m *memPlaces) PlaceNames(_ context.Context, keys []PlaceKey) (map[PlaceKey]string, error) {
	if m.readErr != nil {
		return nil, m.readErr
	}
	out := map[PlaceKey]string{}
	for _, k := range keys {
		if name, ok := m.names[k]; ok {
			out[k] = name
		} else {
			m.queued = append(m.queued, k)
		}
	}
	return out, nil
}

func (m *memPlaces) ClaimPendingPlaces(_ context.Context, limit int, _ time.Duration) ([]PlaceKey, error) {
	if len(m.queued) > limit {
		return m.queued[:limit], nil
	}
	return m.queued, nil
}

func (m *memPlaces) SavePlaces(_ context.Context, labels map[PlaceKey]string) error {
	m.saved = labels
	return nil
}

func (m *memPlaces) PlacesFailed(_ context.Context, keys []PlaceKey) error {
	m.failed = keys
	return nil
}

type fixedLocator struct {
	labels []string
	err    error
}

func (f fixedLocator) PlaceLabels(context.Context, []PlaceKey) ([]string, error) {
	return f.labels, f.err
}

func TestTripsCarryStoredPlaceNamesAndQueueTheRest(t *testing.T) {
	start, end := TripPlace{Lat: 6.60276, Lng: 3.35144}, TripPlace{Lat: 6.60778, Lng: 3.35468}
	store := &memPlaces{names: map[PlaceKey]string{PlaceKeyOf(start.Lat, start.Lng): "Acme Road, Lagos"}}
	u := NewVehicleTraceUseCase(nil, nil).WithPlaceNames(store, slog.Default())
	trips := []VehicleTrip{{Start: start, End: end}, {Start: end, End: start}}

	u.namePlaces(context.Background(), trips)

	if trips[0].Start.Place == nil || *trips[0].Start.Place != "Acme Road, Lagos" || trips[1].End.Place == nil {
		t.Errorf("stored name missing: %+v", trips)
	}
	if trips[0].End.Place != nil || trips[1].Start.Place != nil {
		t.Error("an unnamed end got a place")
	}
	if len(store.queued) != 1 || store.queued[0] != PlaceKeyOf(end.Lat, end.Lng) {
		t.Errorf("queued %v, want the destination once", store.queued)
	}
}

func TestTripsStayUnnamedWhenThePlaceStoreFails(t *testing.T) {
	u := NewVehicleTraceUseCase(nil, nil).WithPlaceNames(&memPlaces{readErr: errors.New("down")}, slog.Default())
	trips := []VehicleTrip{{Start: TripPlace{Lat: 6.6, Lng: 3.3}, End: TripPlace{Lat: 6.7, Lng: 3.4}}}
	u.namePlaces(context.Background(), trips)
	if trips[0].Start.Place != nil || trips[0].End.Place != nil {
		t.Error("want coordinates only")
	}
}

func TestSweepSavesLabelsOrBacksOff(t *testing.T) {
	keys := []PlaceKey{PlaceKeyOf(6.6, 3.3), PlaceKeyOf(6.7, 3.4)}

	ok := &memPlaces{queued: keys}
	if n, err := NewPlaceNameSweep(ok, fixedLocator{labels: []string{"Acme Road, Lagos", ""}}, slog.Default()).RunOnce(context.Background()); err != nil || n != 2 {
		t.Fatalf("RunOnce = %d, %v", n, err)
	}
	if ok.saved[keys[0]] != "Acme Road, Lagos" || ok.saved[keys[1]] != "" || len(ok.saved) != 2 {
		t.Errorf("saved %v", ok.saved)
	}

	down := &memPlaces{queued: keys}
	if _, err := NewPlaceNameSweep(down, fixedLocator{err: errors.New("timeout")}, slog.Default()).RunOnce(context.Background()); err == nil {
		t.Fatal("want the lookup error")
	}
	if len(down.failed) != 2 || down.saved != nil {
		t.Errorf("failed %v saved %v, want both keys left for a retry", down.failed, down.saved)
	}
}
