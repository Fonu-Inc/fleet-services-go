package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
)

type fakeTrackingPublisher struct {
	location domain.LocationUpdate
}

func (f *fakeTrackingPublisher) PublishLocationUpdate(_ context.Context, event domain.LocationUpdate) error {
	f.location = event
	return nil
}

func (f *fakeTrackingPublisher) PublishAlertTriggered(_ context.Context, _ domain.AlertTriggered) error {
	return nil
}

type failOncePublisher struct {
	fakeTrackingPublisher
	failures int
}

func (f *failOncePublisher) PublishLocationUpdate(ctx context.Context, event domain.LocationUpdate) error {
	if f.failures > 0 {
		f.failures--
		return errors.New("bus down")
	}
	return f.fakeTrackingPublisher.PublishLocationUpdate(ctx, event)
}

type fakeLatestLocationRepository struct {
	entry LatestLocation
	byKey map[string]LatestLocation
}

func (f *fakeLatestLocationRepository) Save(location LatestLocation) error {
	f.entry = location
	if f.byKey == nil {
		f.byKey = make(map[string]LatestLocation)
	}
	f.byKey[location.TenantID+"|"+location.VehicleID] = location
	return nil
}

func (f *fakeLatestLocationRepository) Get(tenantID, vehicleID string) (*LatestLocation, error) {
	if f.byKey == nil {
		return nil, nil
	}
	stored, ok := f.byKey[tenantID+"|"+vehicleID]
	if !ok {
		return nil, nil
	}
	return &stored, nil
}

type fakeLocationHistoryRepository struct {
	entry LatestLocation
}

func (f *fakeLocationHistoryRepository) Append(entry LatestLocation) error {
	f.entry = entry
	return nil
}

func (f *fakeLocationHistoryRepository) History(_, _ string, _ int) ([]LatestLocation, error) {
	return nil, nil
}

type fixedTrackingClock struct{ now time.Time }

func (f fixedTrackingClock) Now() time.Time { return f.now }

type fixedTrackingIDGenerator struct{ value string }

func (f fixedTrackingIDGenerator) New(_ string) string { return f.value }

func TestIngestLocationUseCase_Execute(t *testing.T) {
	publisher := &fakeTrackingPublisher{}
	repository := &fakeLatestLocationRepository{}
	historyRepo := &fakeLocationHistoryRepository{}
	useCase := NewIngestLocationUseCase(
		publisher,
		repository,
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-123"},
		"default",
		historyRepo,
		TelemetryConfig{},
		nil,
		nil,
	)

	result, err := useCase.Execute(context.Background(), IngestLocationCommand{
		VehicleID: "vehicle-1",
		DeviceID:  "device-1",
		Latitude:  6.5,
		Longitude: 3.4,
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if !result.Published {
		t.Fatalf("expected published=true")
	}
	if result.Subject != "tm.default.vehicle.location.updated" {
		t.Fatalf("unexpected subject: %s", result.Subject)
	}
	if repository.entry.VehicleID != "vehicle-1" {
		t.Fatalf("expected stored vehicle id, got %s", repository.entry.VehicleID)
	}
}

func TestIngestLocationUseCase_Execute_CarriesProtocolToPublishedEvent(t *testing.T) {
	publisher := &fakeTrackingPublisher{}
	repository := &fakeLatestLocationRepository{}
	historyRepo := &fakeLocationHistoryRepository{}
	useCase := NewIngestLocationUseCase(
		publisher,
		repository,
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-123"},
		"default",
		historyRepo,
		TelemetryConfig{},
		nil,
		nil,
	)

	_, err := useCase.Execute(context.Background(), IngestLocationCommand{
		VehicleID: "vehicle-1",
		DeviceID:  "device-1",
		Latitude:  6.5,
		Longitude: 3.4,
		Protocol:  "teltonika",
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if publisher.location.Protocol != "teltonika" {
		t.Fatalf("expected published event to carry protocol, got %q", publisher.location.Protocol)
	}
}

func TestIngestLocationUseCase_Execute_SkipsDuplicateVendorPosition(t *testing.T) {
	publisher := &fakeTrackingPublisher{}
	repository := &fakeLatestLocationRepository{}
	historyRepo := &fakeLocationHistoryRepository{}
	useCase := NewIngestLocationUseCase(
		publisher,
		repository,
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-123"},
		"default",
		historyRepo,
		TelemetryConfig{},
		nil,
		nil,
	)

	command := IngestLocationCommand{
		VehicleID:        "vehicle-1",
		DeviceID:         "device-1",
		Latitude:         6.5,
		Longitude:        3.4,
		FixTime:          "2026-02-02T11:00:00Z",
		VendorPositionID: "traccar-pos-42",
	}

	first, err := useCase.Execute(context.Background(), command)
	if err != nil {
		t.Fatalf("expected no error on first ingest, got %v", err)
	}
	if !first.Published || first.Skipped {
		t.Fatalf("expected first delivery to publish, got %+v", first)
	}

	// Same Traccar position re-delivered (e.g. a webhook retry after a timeout).
	second, err := useCase.Execute(context.Background(), command)
	if err != nil {
		t.Fatalf("expected no error on retried ingest, got %v", err)
	}
	if !second.Skipped || second.SkipReason != "duplicate_vendor_position" {
		t.Fatalf("expected duplicate_vendor_position skip, got %+v", second)
	}
	if second.Published {
		t.Fatalf("expected retried delivery not to be published")
	}
}

func TestIngestLocationUseCase_Execute_FailedPublishStaysRetryable(t *testing.T) {
	publisher := &failOncePublisher{failures: 1}
	repository := &fakeLatestLocationRepository{}
	useCase := NewIngestLocationUseCase(
		publisher,
		repository,
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-1"},
		"default",
		&fakeLocationHistoryRepository{},
		TelemetryConfig{},
		nil,
		nil,
	)
	command := IngestLocationCommand{
		VehicleID:        "vehicle-1",
		DeviceID:         "device-1",
		Latitude:         6.5,
		Longitude:        3.4,
		FixTime:          "2026-02-02T11:00:00Z",
		VendorPositionID: "traccar-pos-7",
	}

	if _, err := useCase.Execute(context.Background(), command); err == nil {
		t.Fatalf("expected publish failure")
	}
	if len(repository.byKey) != 0 {
		t.Fatalf("nothing may be recorded when publish failed")
	}

	retry, err := useCase.Execute(context.Background(), command)
	if err != nil || !retry.Published || retry.Skipped {
		t.Fatalf("expected the retry to publish, got %+v err=%v", retry, err)
	}
}

type failingHistoryRepository struct{ fakeLocationHistoryRepository }

func (*failingHistoryRepository) Append(LatestLocation) error { return errors.New("redis down") }

func TestIngestLocation_HistoryFailureDoesNotFailIngest(t *testing.T) {
	publisher := &fakeTrackingPublisher{}
	useCase := NewIngestLocationUseCase(
		publisher,
		&fakeLatestLocationRepository{},
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-1"},
		"default",
		&failingHistoryRepository{},
		TelemetryConfig{},
		nil,
		nil,
	)

	result, err := useCase.Execute(context.Background(), IngestLocationCommand{
		VehicleID: "vehicle-1", DeviceID: "device-1", Latitude: 6.5, Longitude: 3.4,
	})
	if err != nil || !result.Published {
		t.Fatalf("expected a published fix despite history failure, got %#v, %v", result, err)
	}
}

func TestIngestLocation_DropsFixFromTheFuture(t *testing.T) {
	resolver := newFakeIMEIResolver()
	_ = resolver.Upsert(DeviceIdentity{IMEI: "359779090012345", TenantID: "tenant-9", VehicleUUID: "vehicle-uuid-9", DeviceID: "device-uuid-9"})
	repository := &fakeLatestLocationRepository{}
	useCase := NewIngestLocationUseCase(&fakeTrackingPublisher{}, repository,
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-1"}, "default", &fakeLocationHistoryRepository{},
		TelemetryConfig{}, resolver, &fakeTelemetryStore{})

	result, err := useCase.Execute(context.Background(), IngestLocationCommand{
		IMEI: "359779090012345", Latitude: 6.5, Longitude: 3.4, FixTime: "2045-02-02T11:00:00Z",
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !result.Skipped || result.SkipReason != "future_fix" {
		t.Fatalf("expected future_fix skip, got %+v", result)
	}
	if repository.entry.VehicleID != "" || len(repository.byKey) != 0 {
		t.Fatalf("a future fix must not become the latest position")
	}
}

type alarmTrackingPublisher struct {
	heartbeatTrackingPublisher
	locations []domain.LocationUpdate
	alarms    []domain.AlarmRaised
}

func (p *alarmTrackingPublisher) PublishLocationUpdate(_ context.Context, event domain.LocationUpdate) error {
	p.locations = append(p.locations, event)
	return nil
}

func (p *alarmTrackingPublisher) PublishAlarmRaised(_ context.Context, event domain.AlarmRaised) error {
	p.alarms = append(p.alarms, event)
	return nil
}

func TestIngestLocation_SkippedAlarmIsRaised(t *testing.T) {
	const imei = "359779090012345"
	now := time.Date(2026, 2, 2, 11, 0, 30, 0, time.UTC)
	firstFix := time.Date(2026, 2, 2, 11, 0, 0, 0, time.UTC)
	seed := IngestLocationCommand{IMEI: imei, Latitude: 6.5, Longitude: 3.4, FixTime: "2026-02-02T11:00:00Z"}
	withID := func(cmd IngestLocationCommand, id string) IngestLocationCommand {
		cmd.VendorPositionID = id
		return cmd
	}

	cases := []struct {
		name       string
		telemetry  TelemetryConfig
		seed       IngestLocationCommand
		next       IngestLocationCommand
		wantReason string
		wantCoords bool
	}{
		{
			name: "no_fix",
			seed: seed,
			next: IngestLocationCommand{IMEI: imei, Latitude: 6.5, Longitude: 3.4, NoFix: true,
				FixTime: "2026-02-02T11:00:00Z", VendorPositionID: "p2"},
			wantReason: "no_gps_fix",
		},
		{
			name:       "out_of_order_pod_stamp",
			seed:       seed,
			next:       IngestLocationCommand{IMEI: imei, Latitude: 6.51, Longitude: 3.41, FixTime: "2026-02-02T11:00:00Z"},
			wantReason: "out_of_order",
			wantCoords: true,
		},
		{
			name:       "filter_repeated_fix_time",
			seed:       withID(seed, "p1"),
			next:       IngestLocationCommand{IMEI: imei, Latitude: 6.51, Longitude: 3.41, FixTime: "2026-02-02T11:00:00Z", VendorPositionID: "p2"},
			wantReason: "out_of_order",
			wantCoords: true,
		},
		{
			name:       "filter_impossible_jump",
			telemetry:  TelemetryConfig{MaxSpeedKPH: 200},
			seed:       withID(seed, "p1"),
			next:       IngestLocationCommand{IMEI: imei, Latitude: 7.5, Longitude: 3.4, FixTime: "2026-02-02T11:00:10Z", VendorPositionID: "p2"},
			wantReason: "impossible_jump",
			wantCoords: true,
		},
	}

	for _, tc := range cases {
		for _, alarm := range []string{"", "hardBraking"} {
			t.Run(tc.name+"/alarm="+alarm, func(t *testing.T) {
				resolver := newFakeIMEIResolver()
				_ = resolver.Upsert(DeviceIdentity{IMEI: imei, TenantID: "tenant-9", VehicleUUID: "vehicle-9", DeviceID: "device-9"})
				publisher := &alarmTrackingPublisher{}
				repository := &fakeLatestLocationRepository{}
				useCase := NewIngestLocationUseCase(publisher, repository, fixedTrackingClock{now: now},
					fixedTrackingIDGenerator{value: "evt-1"}, "default", &fakeLocationHistoryRepository{},
					tc.telemetry, resolver, &fakeTelemetryStore{})

				if r, err := useCase.Execute(context.Background(), tc.seed); err != nil || !r.Published {
					t.Fatalf("seed fix must publish, got %+v err=%v", r, err)
				}
				stored := repository.byKey["tenant-9|vehicle-9"]

				next := tc.next
				next.Alarm = alarm
				next.VendorReceivedAt = "2026-02-02T11:00:20.500+00:00"
				result, err := useCase.Execute(context.Background(), next)
				if err != nil {
					t.Fatalf("unexpected error %v", err)
				}
				if !result.Skipped || result.SkipReason != tc.wantReason || result.Published {
					t.Fatalf("expected skip %s, got %+v", tc.wantReason, result)
				}
				if len(publisher.locations) != 1 {
					t.Fatalf("skipped packet must not publish a location, got %d", len(publisher.locations))
				}
				if repository.byKey["tenant-9|vehicle-9"] != stored {
					t.Fatal("latest location must not move")
				}
				if last, _ := useCase.lastFix.Load("tenant-9|vehicle-9"); last != firstFix {
					t.Fatalf("lastFix moved to %v", last)
				}

				if alarm == "" {
					if len(publisher.alarms) != 0 {
						t.Fatalf("no alarm expected, got %+v", publisher.alarms)
					}
					return
				}
				if len(publisher.alarms) != 1 {
					t.Fatalf("expected one alarm, got %d", len(publisher.alarms))
				}
				got := publisher.alarms[0]
				if got.Subject() != "tm.tenant-9.vehicle.alarm.raised" || got.Alarm != alarm ||
					got.VehicleID != "vehicle-9" || got.DeviceID != "device-9" || got.IMEI != imei ||
					got.VendorPositionID != tc.next.VendorPositionID || got.FixTimeRFC != tc.next.FixTime {
					t.Fatalf("unexpected alarm %+v", got)
				}
				if want := time.Date(2026, 2, 2, 11, 0, 20, 500_000_000, time.UTC); !got.AlarmAt.Equal(want) {
					t.Fatalf("alarm_at = %v, want %v", got.AlarmAt, want)
				}
				if hasCoords := got.Latitude != nil && got.Longitude != nil; hasCoords != tc.wantCoords {
					t.Fatalf("coordinates present = %v, want %v", hasCoords, tc.wantCoords)
				}
				if tc.wantCoords && (*got.Latitude != tc.next.Latitude || *got.Longitude != tc.next.Longitude) {
					t.Fatalf("unexpected coordinates %v,%v", *got.Latitude, *got.Longitude)
				}
			})
		}
	}
}

func TestIngestLocation_DuplicateVendorPositionRaisesNoAlarm(t *testing.T) {
	publisher := &alarmTrackingPublisher{}
	useCase := NewIngestLocationUseCase(publisher, &fakeLatestLocationRepository{},
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 30, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-1"}, "default", &fakeLocationHistoryRepository{},
		TelemetryConfig{}, nil, nil)
	command := IngestLocationCommand{
		VehicleID: "vehicle-1", DeviceID: "device-1", Latitude: 6.5, Longitude: 3.4,
		FixTime: "2026-02-02T11:00:00Z", VendorPositionID: "p1", Alarm: "sos",
	}

	if r, err := useCase.Execute(context.Background(), command); err != nil || !r.Published {
		t.Fatalf("first delivery must publish, got %+v err=%v", r, err)
	}
	r, err := useCase.Execute(context.Background(), command)
	if err != nil || r.SkipReason != "duplicate_vendor_position" {
		t.Fatalf("expected duplicate skip, got %+v err=%v", r, err)
	}
	if len(publisher.alarms) != 0 || len(publisher.locations) != 1 {
		t.Fatalf("a duplicate must publish nothing, got %d alarms %d locations", len(publisher.alarms), len(publisher.locations))
	}
	if publisher.locations[0].VendorPositionID != "p1" {
		t.Fatalf("location update must carry vendor_position_id, got %q", publisher.locations[0].VendorPositionID)
	}
}

func TestIngestLocation_AlarmPublishFailureIsRetryable(t *testing.T) {
	publisher := &failingAlarmPublisher{}
	useCase := NewIngestLocationUseCase(publisher, &fakeLatestLocationRepository{},
		fixedTrackingClock{now: time.Date(2026, 2, 2, 11, 0, 30, 0, time.UTC)},
		fixedTrackingIDGenerator{value: "evt-1"}, "default", &fakeLocationHistoryRepository{},
		TelemetryConfig{}, nil, nil)

	_, err := useCase.Execute(context.Background(), IngestLocationCommand{
		VehicleID: "vehicle-1", DeviceID: "device-1", Latitude: 6.5, Longitude: 3.4, NoFix: true, Alarm: "powerCut",
	})
	if !errors.Is(err, ErrIngestUnavailable) {
		t.Fatalf("expected ErrIngestUnavailable, got %v", err)
	}
}

type failingAlarmPublisher struct{ fakeTrackingPublisher }

func (*failingAlarmPublisher) PublishAlarmRaised(context.Context, domain.AlarmRaised) error {
	return errors.New("bus down")
}
