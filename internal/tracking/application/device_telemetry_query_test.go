package application

import (
	"context"
	"sort"
	"testing"
	"time"
)

type fakeTelemetryStore struct {
	samples []TelemetrySample
}

func (f *fakeTelemetryStore) SaveSample(_ context.Context, s TelemetrySample) error {
	f.samples = append(f.samples, s)
	return nil
}

func (f *fakeTelemetryStore) LatestSample(_ context.Context, tenantID, deviceID string) (*TelemetrySample, bool, error) {
	var latest *TelemetrySample
	for i := range f.samples {
		s := f.samples[i]
		if s.TenantID != tenantID || s.DeviceID != deviceID {
			continue
		}
		if latest == nil || s.ObservedAt.After(latest.ObservedAt) {
			cp := s
			latest = &cp
		}
	}
	if latest == nil {
		return nil, false, nil
	}
	return latest, true, nil
}

func (f *fakeTelemetryStore) SampleHistory(_ context.Context, tenantID, deviceID string, since time.Time, limit int) ([]TelemetrySample, error) {
	out := make([]TelemetrySample, 0)
	for _, s := range f.samples {
		if s.TenantID == tenantID && s.DeviceID == deviceID && !s.ObservedAt.Before(since) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObservedAt.After(out[j].ObservedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeTelemetryStore) Aggregates(_ context.Context, tenantID, deviceID string, since, until time.Time) (TelemetryAggregates, error) {
	var count int
	var min, max time.Time
	for _, s := range f.samples {
		if s.TenantID != tenantID || s.DeviceID != deviceID || s.ObservedAt.Before(since) || !s.ObservedAt.Before(until) {
			continue
		}
		count++
		if min.IsZero() || s.ObservedAt.Before(min) {
			min = s.ObservedAt
		}
		if s.ObservedAt.After(max) {
			max = s.ObservedAt
		}
	}
	agg := TelemetryAggregates{SampleCount: count}
	if count > 1 {
		avg := max.Sub(min).Seconds() / float64(count-1)
		agg.AvgIntervalSeconds = &avg
	}
	return agg, nil
}

func (f *fakeTelemetryStore) FirmwareHistory(_ context.Context, tenantID, deviceID string) ([]FirmwareReport, error) {
	seen := map[string]bool{}
	out := make([]FirmwareReport, 0)
	for _, s := range f.samples {
		if s.TenantID == tenantID && s.DeviceID == deviceID && s.FirmwareVersion != "" && !seen[s.FirmwareVersion] {
			seen[s.FirmwareVersion] = true
			out = append(out, FirmwareReport{Version: s.FirmwareVersion})
		}
	}
	return out, nil
}

func (f *fakeTelemetryStore) LastReconnect(ctx context.Context, tenantID, deviceID string, since time.Time, gap time.Duration) (time.Time, bool, error) {
	history, _ := f.SampleHistory(ctx, tenantID, deviceID, since, 0)
	for i := 0; i+1 < len(history); i++ {
		if history[i].ObservedAt.Sub(history[i+1].ObservedAt) > gap {
			return history[i].ObservedAt, true, nil
		}
	}
	if len(history) == 0 {
		return time.Time{}, false, nil
	}
	return history[len(history)-1].ObservedAt, false, nil
}

func TestDeriveHealth(t *testing.T) {
	now := time.Date(2026, 2, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		last time.Time
		want DeviceHealth
	}{
		{"online", now.Add(-5 * time.Minute), DeviceHealthOnline},
		{"degraded", now.Add(-25 * time.Minute), DeviceHealthDegraded},
		{"offline", now.Add(-40 * time.Minute), DeviceHealthOffline},
		{"unknown", time.Time{}, DeviceHealthUnknown},
	}
	for _, c := range cases {
		if got := DeriveHealth(c.last, now, 600); got != c.want {
			t.Fatalf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func seededQueryUseCase() (*DeviceTelemetryQueryUseCase, time.Time) {
	now := time.Date(2026, 2, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeTelemetryStore{}
	sig1, bat1 := -70.0, 80.0
	sig2, bat2 := -65.0, 78.0
	_ = store.SaveSample(context.Background(), TelemetrySample{
		TenantID: "t1", DeviceID: "d1", VehicleID: "v1", IMEI: "359779090012345",
		Latitude: 6.5, Longitude: 3.4, SignalStrength: &sig1, BatteryLevel: &bat1,
		FirmwareVersion: "1.0.0", ObservedAt: now.Add(-5 * time.Minute),
	})
	_ = store.SaveSample(context.Background(), TelemetrySample{
		TenantID: "t1", DeviceID: "d1", VehicleID: "v1", IMEI: "359779090012345",
		Latitude: 6.6, Longitude: 3.5, SignalStrength: &sig2, BatteryLevel: &bat2,
		FirmwareVersion: "1.0.0", Protocol: "teltonika", ObservedAt: now.Add(-2 * time.Minute),
	})
	return NewDeviceTelemetryQueryUseCase(store, fixedTrackingClock{now: now}, 600, nil), now
}

type fakeSIMResolver struct {
	sims map[string]DeviceSIM
}

func simTestKey(tenantID, deviceID string) string { return tenantID + "|" + deviceID }

func (f *fakeSIMResolver) Resolve(tenantID, deviceID string) (*DeviceSIM, error) {
	sim, ok := f.sims[simTestKey(tenantID, deviceID)]
	if !ok {
		return nil, nil
	}
	return &sim, nil
}
func (f *fakeSIMResolver) Upsert(sim DeviceSIM) error {
	f.sims[simTestKey(sim.TenantID, sim.DeviceID)] = sim
	return nil
}
func (f *fakeSIMResolver) Evict(tenantID, deviceID string) error {
	delete(f.sims, simTestKey(tenantID, deviceID))
	return nil
}

func TestDeviceQuery_OverviewIncludesSIM(t *testing.T) {
	uc, _ := seededQueryUseCase()
	uc.simResolver = &fakeSIMResolver{sims: map[string]DeviceSIM{
		"t1|d1": {TenantID: "t1", DeviceID: "d1", ICCID: "8934071100001", Carrier: "MTN", Plan: "iot_basic", Status: "assigned", DataUsageMB: 120, DataLimitMB: 500},
	}}

	overview, err := uc.Overview(context.Background(), "t1", "d1")
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview.SIM == nil || overview.SIM.ICCID != "8934071100001" || overview.SIM.Carrier != "MTN" {
		t.Fatalf("expected SIM block populated, got %+v", overview.SIM)
	}

	other, err := uc.Overview(context.Background(), "t2", "d1")
	if err != nil {
		t.Fatalf("overview other tenant: %v", err)
	}
	if other.SIM != nil {
		t.Fatalf("SIM must not leak across tenants, got %+v", other.SIM)
	}

	bare, err := uc.Overview(context.Background(), "t1", "unknown-device")
	if err != nil {
		t.Fatalf("overview unknown: %v", err)
	}
	if bare.SIM != nil {
		t.Fatalf("expected nil SIM for unlinked device, got %+v", bare.SIM)
	}
}

func TestDeviceQuery_OverviewAndConnectivity(t *testing.T) {
	uc, _ := seededQueryUseCase()

	overview, err := uc.Overview(context.Background(), "t1", "d1")
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	if overview.Health != string(DeviceHealthOnline) {
		t.Fatalf("expected online, got %s", overview.Health)
	}
	if overview.BatteryLevel == nil || *overview.BatteryLevel != 78.0 {
		t.Fatalf("expected latest battery 78, got %v", overview.BatteryLevel)
	}
	if overview.VehicleID != "v1" {
		t.Fatalf("expected vehicle v1, got %s", overview.VehicleID)
	}

	conn, err := uc.Connectivity(context.Background(), "t1", "d1")
	if err != nil {
		t.Fatalf("connectivity: %v", err)
	}
	if conn.SampleCount24h != 2 {
		t.Fatalf("expected 2 samples, got %d", conn.SampleCount24h)
	}
	if conn.ReportingIntervalSeconds == nil || *conn.ReportingIntervalSeconds != 180 {
		t.Fatalf("expected 180s interval, got %v", conn.ReportingIntervalSeconds)
	}
	if conn.Heartbeat.OnlineThresholdSeconds != 600 || conn.Heartbeat.OfflineThresholdSeconds != 1800 {
		t.Fatalf("expected thresholds 600/1800, got %d/%d", conn.Heartbeat.OnlineThresholdSeconds, conn.Heartbeat.OfflineThresholdSeconds)
	}
	if conn.Heartbeat.ExpectedIntervalSeconds == nil || *conn.Heartbeat.ExpectedIntervalSeconds != 180 {
		t.Fatalf("expected heartbeat interval 180, got %v", conn.Heartbeat.ExpectedIntervalSeconds)
	}
	if conn.LastTelemetry != conn.LastContact || conn.LastTelemetry == "" {
		t.Fatalf("expected last_telemetry == last_contact, got %q vs %q", conn.LastTelemetry, conn.LastContact)
	}
	if conn.LastHealthCheck.Result != string(DeviceHealthOnline) || conn.LastHealthCheck.At != "2026-02-02T11:55:00Z" || !conn.LastHealthCheck.AtLeast {
		t.Fatalf("expected online since at least the first report, got %+v", conn.LastHealthCheck)
	}
}

func TestDeviceQuery_HealthChangeDates(t *testing.T) {
	uc, now := seededQueryUseCase()
	store := uc.store.(*fakeTelemetryStore)
	_ = store.SaveSample(context.Background(), TelemetrySample{TenantID: "t1", DeviceID: "d2", ObservedAt: now.Add(-60 * time.Minute)})
	_ = store.SaveSample(context.Background(), TelemetrySample{TenantID: "t1", DeviceID: "d2", ObservedAt: now.Add(-30 * time.Minute)})
	_ = store.SaveSample(context.Background(), TelemetrySample{TenantID: "t1", DeviceID: "d2", ObservedAt: now.Add(-1 * time.Minute)})
	_ = store.SaveSample(context.Background(), TelemetrySample{TenantID: "t1", DeviceID: "d3", ObservedAt: now.Add(-15 * time.Minute)})

	reconnected, _ := uc.Connectivity(context.Background(), "t1", "d2")
	if reconnected.LastHealthCheck.At != now.Add(-1*time.Minute).Format(time.RFC3339) || reconnected.LastHealthCheck.AtLeast {
		t.Fatalf("expected online since the report after the gap, got %+v", reconnected.LastHealthCheck)
	}
	degraded, _ := uc.Connectivity(context.Background(), "t1", "d3")
	if degraded.LastHealthCheck.Result != string(DeviceHealthDegraded) || degraded.LastHealthCheck.At != now.Add(-5*time.Minute).Format(time.RFC3339) {
		t.Fatalf("expected degraded since the timeout passed, got %+v", degraded.LastHealthCheck)
	}
}

func TestDeviceQuery_TelemetryAndFirmware(t *testing.T) {
	uc, _ := seededQueryUseCase()

	tel, err := uc.Telemetry(context.Background(), "t1", "d1", 100, 0)
	if err != nil {
		t.Fatalf("telemetry: %v", err)
	}
	if tel.Latest == nil || len(tel.History) != 2 {
		t.Fatalf("expected latest + 2 history, got %v / %d", tel.Latest, len(tel.History))
	}
	if tel.Aggregates.DataQualityPct == nil {
		t.Fatalf("expected data quality computed")
	}

	fw, err := uc.Firmware(context.Background(), "t1", "d1")
	if err != nil {
		t.Fatalf("firmware: %v", err)
	}
	if fw.CurrentVersion != "1.0.0" || len(fw.History) != 1 {
		t.Fatalf("expected current 1.0.0 + 1 history, got %s / %d", fw.CurrentVersion, len(fw.History))
	}
	if fw.Protocol != "teltonika" {
		t.Fatalf("expected protocol teltonika, got %q", fw.Protocol)
	}
}

func TestDeviceQuery_NilStoreDegrades(t *testing.T) {
	uc := NewDeviceTelemetryQueryUseCase(nil, fixedTrackingClock{now: time.Now().UTC()}, 600, nil)
	ov, err := uc.Overview(context.Background(), "t1", "d1")
	if err != nil || ov.Health != string(DeviceHealthUnknown) {
		t.Fatalf("expected unknown health on nil store, got %s err %v", ov.Health, err)
	}
}
