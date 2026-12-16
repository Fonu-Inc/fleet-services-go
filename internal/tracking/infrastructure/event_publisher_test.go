package infrastructure

import (
	"testing"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
)

func TestLocationEnvelopeCarriesDeviceAlarm(t *testing.T) {
	base := domain.LocationUpdate{
		EventID: "evt-1", OccurredAt: time.Now(), TenantID: "t1", VehicleID: "v1", DeviceID: "d1",
		FixTimeRFC: "2026-11-23T10:00:00Z",
	}
	withAlarm := base
	withAlarm.Alarm = " hardBraking "

	update, err := domain.NewLocationUpdate(withAlarm)
	if err != nil {
		t.Fatal(err)
	}
	if got := (&EventPublisher{}).locationEnvelope(update).Data["alarm"]; got != "hardBraking" {
		t.Fatalf("alarm = %v, want hardBraking", got)
	}

	plain, err := domain.NewLocationUpdate(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := (&EventPublisher{}).locationEnvelope(plain).Data["alarm"]; ok {
		t.Fatal("a fix without an alarm should not carry one")
	}
}

func TestLocationEnvelopeCarriesDedupeKeys(t *testing.T) {
	update, err := domain.NewLocationUpdate(domain.LocationUpdate{
		EventID: "evt-1", OccurredAt: time.Now(), TenantID: "t1", VehicleID: "v1", DeviceID: "d1",
		FixTimeRFC: "2026-11-23T10:00:00Z", VendorPositionID: "42",
		ReceivedAt: time.Date(2026, 11, 23, 10, 0, 1, 0, time.FixedZone("WAT", 3600)),
	})
	if err != nil {
		t.Fatal(err)
	}
	data := (&EventPublisher{}).locationEnvelope(update).Data
	if data["vendor_position_id"] != "42" || data["received_at"] != "2026-11-23T09:00:01Z" {
		t.Fatalf("unexpected dedupe keys %v %v", data["vendor_position_id"], data["received_at"])
	}

	plain, _ := domain.NewLocationUpdate(domain.LocationUpdate{
		EventID: "evt-1", OccurredAt: time.Now(), TenantID: "t1", VehicleID: "v1", DeviceID: "d1", FixTimeRFC: "2026-11-23T10:00:00Z",
	})
	data = (&EventPublisher{}).locationEnvelope(plain).Data
	if _, ok := data["received_at"]; ok {
		t.Fatal("received_at must be absent when unknown")
	}
	if _, ok := data["vendor_position_id"]; ok {
		t.Fatal("vendor_position_id must be absent when unknown")
	}
}

func TestAlarmEnvelope(t *testing.T) {
	lat, lng, speed := 6.5, 3.4, 42.0
	event := domain.AlarmRaised{
		EventID: "evt-2", OccurredAt: time.Now(), TenantID: "t1", VehicleID: "v1", DeviceID: "d1", IMEI: "359",
		Alarm: "hardBraking", AlarmAt: time.Date(2026, 11, 23, 10, 0, 1, 0, time.UTC), VendorPositionID: "43",
		FixTimeRFC: "2026-11-23T10:00:00Z", Latitude: &lat, Longitude: &lng, SpeedKPH: &speed,
	}
	envelope := alarmEnvelope(event)
	if event.Subject() != "tm.t1.vehicle.alarm.raised" || envelope.Type != "vehicle.alarm.raised" {
		t.Fatalf("unexpected subject/type %s %s", event.Subject(), envelope.Type)
	}
	d := envelope.Data
	if d["alarm"] != "hardBraking" || d["alarm_at"] != "2026-11-23T10:00:01Z" || d["vendor_position_id"] != "43" ||
		d["fix_time"] != "2026-11-23T10:00:00Z" || d["lat"] != 6.5 || d["lng"] != 3.4 || d["speed_kph"] != 42.0 {
		t.Fatalf("unexpected data %v", d)
	}
	if _, ok := d["heading"]; ok {
		t.Fatal("heading must be absent when unknown")
	}

	event.Latitude, event.Longitude = nil, nil
	for _, key := range []string{"lat", "lng", "speed_kph"} {
		if _, ok := alarmEnvelope(event).Data[key]; ok {
			t.Fatalf("%s must be absent without a valid fix", key)
		}
	}
}
