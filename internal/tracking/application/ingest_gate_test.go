package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/logger"
)

type gateClock struct{ now time.Time }

func (c *gateClock) Now() time.Time { return c.now }

type fakeSource struct {
	snapshot SuspensionSnapshot
	err      error
}

func (f *fakeSource) Load(context.Context) (SuspensionSnapshot, error) { return f.snapshot, f.err }

type fakeIndex struct{ members map[string]struct{} }

func (f *fakeIndex) Members() ([]string, error) {
	out := []string{}
	for m := range f.members {
		out = append(out, m)
	}
	return out, nil
}
func (f *fakeIndex) Add(imeis ...string) error {
	for _, i := range imeis {
		f.members[i] = struct{}{}
	}
	return nil
}
func (f *fakeIndex) Remove(imeis ...string) error {
	for _, i := range imeis {
		delete(f.members, i)
	}
	return nil
}

type fakeSeen struct{ writes []string }

func (f *fakeSeen) RecordSeen(id string, _ time.Time) error {
	f.writes = append(f.writes, id)
	return nil
}

type fakeGateMetrics struct {
	blocked map[string]int
	reloads int
}

func (f *fakeGateMetrics) Blocked(reason string) { f.blocked[reason]++ }
func (f *fakeGateMetrics) ReloadFailed()         { f.reloads++ }

func snapshotOf(tenants []string, imeis []string) SuspensionSnapshot {
	s := SuspensionSnapshot{Tenants: map[string]struct{}{}, IMEIs: map[string]struct{}{}}
	for _, t := range tenants {
		s.Tenants[t] = struct{}{}
	}
	for _, i := range imeis {
		s.IMEIs[i] = struct{}{}
	}
	return s
}

type gateHarness struct {
	gate      *IngestGate
	sync      *SuspensionSync
	source    *fakeSource
	resolver  *fakeIMEIResolver
	seen      *fakeSeen
	metrics   *fakeGateMetrics
	publisher *fakeTrackingPublisher
	clock     *gateClock
	ingest    *IngestLocationUseCase
}

func newGateHarness() *gateHarness {
	h := &gateHarness{
		source:    &fakeSource{},
		resolver:  newFakeIMEIResolver(),
		seen:      &fakeSeen{},
		metrics:   &fakeGateMetrics{blocked: map[string]int{}},
		publisher: &fakeTrackingPublisher{},
		clock:     &gateClock{now: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)},
	}
	log := logger.New("test")
	h.gate = NewIngestGate(h.seen, h.metrics, h.clock, log)
	h.sync = NewSuspensionSync(h.source, h.gate, h.resolver, &fakeIndex{members: map[string]struct{}{}}, log)
	h.ingest = NewIngestLocationUseCase(
		h.publisher, &fakeLatestLocationRepository{}, h.clock, fixedTrackingIDGenerator{value: "evt-1"},
		"default", &fakeLocationHistoryRepository{}, TelemetryConfig{}, h.resolver, nil,
	).WithGate(h.gate)
	return h
}

func (h *gateHarness) send(cmd IngestLocationCommand) IngestLocationResult {
	cmd.Latitude, cmd.Longitude = 6.5, 3.4
	h.clock.now = h.clock.now.Add(time.Second)
	result, err := h.ingest.Execute(context.Background(), cmd)
	if err != nil {
		panic(err)
	}
	return result
}

func (h *gateHarness) reload(snapshot SuspensionSnapshot) {
	h.source.snapshot, h.source.err = snapshot, nil
	if err := h.sync.Reload(context.Background()); err != nil {
		panic(err)
	}
}

func envelopeFor(tenantID string) eventbus.EventEnvelope {
	return eventbus.EventEnvelope{TenantID: tenantID, Data: map[string]any{"tenant_id": tenantID}}
}

func TestIngestGate_SuspendAndReinstateByEvent(t *testing.T) {
	h := newGateHarness()
	events := NewConsumeTenantSuspensionUseCase(h.gate)
	cmd := IngestLocationCommand{TenantID: "t1", VehicleID: "v1", DeviceID: "d1"}

	if r := h.send(cmd); !r.Published {
		t.Fatalf("open tenant must pass, got %+v", r)
	}
	h.publisher.location.EventID = ""

	_ = events.HandleSuspended(context.Background(), envelopeFor("t1"))
	r := h.send(cmd)
	if !r.Skipped || r.SkipReason != SkipTenantSuspended || r.Published {
		t.Fatalf("suspended tenant must be dropped, got %+v", r)
	}
	if h.publisher.location.EventID != "" {
		t.Fatal("blocked message must not publish")
	}
	if h.metrics.blocked[SkipTenantSuspended] != 1 {
		t.Fatalf("blocked counter, got %v", h.metrics.blocked)
	}

	_ = events.HandleReinstated(context.Background(), envelopeFor("t1"))
	if r := h.send(cmd); !r.Published {
		t.Fatalf("reinstated tenant must reopen, got %+v", r)
	}
}

func TestIngestGate_DeviceBlocking(t *testing.T) {
	const imei = "359779090012345"
	tests := []struct {
		name     string
		identity *DeviceIdentity
		imeis    []string
		cmd      IngestLocationCommand
		want     string
	}{
		{"warm identity suspended", &DeviceIdentity{IMEI: imei, TenantID: "t1", Suspended: true}, nil, IngestLocationCommand{IMEI: imei}, SkipDeviceSuspended},
		{"cold cache imei in list", nil, []string{imei}, IngestLocationCommand{IMEI: imei, TenantID: "t9"}, SkipDeviceSuspended},
		{"spoofed body tenant loses to resolved tenant", &DeviceIdentity{IMEI: imei, TenantID: "bad"}, nil, IngestLocationCommand{IMEI: imei, TenantID: "good"}, SkipTenantSuspended},
		{"warm identity not suspended beats stale list", &DeviceIdentity{IMEI: imei, TenantID: "t1"}, []string{imei}, IngestLocationCommand{IMEI: imei}, ""},
		{"unknown imei is quarantined", nil, nil, IngestLocationCommand{IMEI: imei, TenantID: "t9"}, SkipUnknownDevice},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newGateHarness()
			if tt.identity != nil {
				_ = h.resolver.Upsert(*tt.identity)
			}
			h.gate.Replace(snapshotOf([]string{"bad"}, tt.imeis), h.clock.now)
			r := h.send(tt.cmd)
			if r.SkipReason != tt.want {
				t.Fatalf("want %q got %+v", tt.want, r)
			}
		})
	}
}

func TestIngestGate_SpoofedTenantCannotUnblockSuspendedTenantDevice(t *testing.T) {
	h := newGateHarness()
	_ = h.resolver.Upsert(DeviceIdentity{IMEI: "111", TenantID: "t-suspended"})
	h.gate.Replace(snapshotOf([]string{"t-suspended"}, nil), h.clock.now)
	r := h.send(IngestLocationCommand{IMEI: "111", TenantID: "t-clean"})
	if r.SkipReason != SkipTenantSuspended {
		t.Fatalf("got %+v", r)
	}
}

func TestIngestGate_UnknownIMEI(t *testing.T) {
	tests := []struct {
		name   string
		tenant string
		list   []string
		want   string
	}{
		{"quarantines clean tenant", "t1", nil, SkipUnknownDevice},
		{"blocks suspended body tenant", "t-bad", nil, SkipTenantSuspended},
		{"blocks listed imei", "t1", []string{"999"}, SkipDeviceSuspended},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newGateHarness()
			h.gate.Replace(snapshotOf([]string{"t-bad"}, tt.list), h.clock.now)
			r := h.send(IngestLocationCommand{IMEI: "999", TenantID: tt.tenant})
			if r.SkipReason != tt.want {
				t.Fatalf("want %q got %+v", tt.want, r)
			}
		})
	}
}

func TestSuspensionSync_ReloadHealsMissedEventsBothWays(t *testing.T) {
	h := newGateHarness()
	_ = h.resolver.Upsert(DeviceIdentity{IMEI: "111", TenantID: "t1"})
	cmd := IngestLocationCommand{TenantID: "t1", VehicleID: "v", DeviceID: "d"}

	h.reload(snapshotOf([]string{"t1"}, []string{"111"}))
	if r := h.send(cmd); r.SkipReason != SkipTenantSuspended {
		t.Fatalf("missed suspend event must be recovered, got %+v", r)
	}
	if id, _ := h.resolver.Resolve("111"); !id.Suspended {
		t.Fatal("stale identity flag must be set by reload")
	}
	if r := h.send(IngestLocationCommand{IMEI: "111"}); r.SkipReason != SkipTenantSuspended {
		t.Fatalf("got %+v", r)
	}

	h.reload(snapshotOf(nil, nil))
	if r := h.send(cmd); !r.Published {
		t.Fatalf("missed reinstate event must be recovered, got %+v", r)
	}
	if id, _ := h.resolver.Resolve("111"); id.Suspended {
		t.Fatal("stale identity flag must be cleared by reload")
	}
}

func TestSuspensionSync_EventDuringLoadIsNotUndone(t *testing.T) {
	h := newGateHarness()
	events := NewConsumeTenantSuspensionUseCase(h.gate)
	started := h.gate.Begin()
	h.clock.now = h.clock.now.Add(time.Second)
	_ = events.HandleSuspended(context.Background(), envelopeFor("t-new"))
	h.gate.Replace(snapshotOf(nil, nil), started)
	if r := h.send(IngestLocationCommand{TenantID: "t-new", VehicleID: "v", DeviceID: "d"}); r.SkipReason != SkipTenantSuspended {
		t.Fatalf("got %+v", r)
	}
}

func TestSuspensionSync_StartupAndRestart(t *testing.T) {
	h := newGateHarness()
	h.source.err = errors.New("auth down")
	if err := h.sync.LoadInitial(context.Background(), 2, time.Millisecond); err == nil {
		t.Fatal("expected failure")
	}
	if h.gate.Ready() {
		t.Fatal("gate must stay not ready until first load succeeds")
	}
	if h.metrics.reloads != 2 {
		t.Fatalf("failures counted, got %d", h.metrics.reloads)
	}

	h.source.err = nil
	h.source.snapshot = snapshotOf([]string{"t1"}, nil)
	if err := h.sync.LoadInitial(context.Background(), 2, time.Millisecond); err != nil || !h.gate.Ready() {
		t.Fatalf("load should succeed: %v ready=%v", err, h.gate.Ready())
	}

	restarted := NewIngestGate(h.seen, h.metrics, h.clock, logger.New("test"))
	if restarted.Ready() {
		t.Fatal("fresh pod starts not ready")
	}
	if err := NewSuspensionSync(h.source, restarted, h.resolver, &fakeIndex{members: map[string]struct{}{}}, logger.New("test")).Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if restarted.Evaluate("t1", nil, "") != SkipTenantSuspended {
		t.Fatal("restarted pod must block suspended tenant after load")
	}
}

func TestSuspensionSync_ReloadFailureKeepsLastSets(t *testing.T) {
	h := newGateHarness()
	h.reload(snapshotOf([]string{"t1"}, []string{"111"}))
	h.source.err = errors.New("fleet 503")
	if err := h.sync.Reload(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	if h.gate.Evaluate("t1", nil, "") != SkipTenantSuspended || h.gate.Evaluate("x", nil, "111") != SkipDeviceSuspended {
		t.Fatal("last known sets must stay in force")
	}
	if h.metrics.reloads != 1 {
		t.Fatalf("reload failure counted, got %d", h.metrics.reloads)
	}
}

func TestIngestGate_SeenRecordAndLogAreThrottled(t *testing.T) {
	h := newGateHarness()
	h.gate.Replace(snapshotOf(nil, []string{"111"}), h.clock.now)
	for i := 0; i < 5; i++ {
		h.send(IngestLocationCommand{IMEI: "111"})
	}
	if len(h.seen.writes) != 1 || h.metrics.blocked[SkipDeviceSuspended] != 5 {
		t.Fatalf("writes=%v blocked=%v", h.seen.writes, h.metrics.blocked)
	}
	h.clock.now = h.clock.now.Add(61 * time.Second)
	h.send(IngestLocationCommand{IMEI: "111"})
	if len(h.seen.writes) != 2 {
		t.Fatalf("expected a second write after a minute, got %v", h.seen.writes)
	}
}

func TestConsumeDeviceIdentity_KeepsSuspendedFlagAndNeverEvicts(t *testing.T) {
	resolver := newFakeIMEIResolver()
	use := NewConsumeDeviceIdentityUseCase(resolver, logger.New("test"))
	handle := func(suspended bool) {
		_ = use.Handle(context.Background(), eventbus.EventEnvelope{TenantID: "t1", Data: map[string]any{
			"imei": "111", "action": "updated", "device_id": "d", "vehicle_id": "v", "suspended": suspended,
		}})
	}
	handle(true)
	if id, _ := resolver.Resolve("111"); id == nil || !id.Suspended || id.VehicleUUID != "v" {
		t.Fatalf("got %+v", id)
	}
	handle(false)
	if id, _ := resolver.Resolve("111"); id == nil || id.Suspended {
		t.Fatalf("reinstate must flip the flag, got %+v", id)
	}
}

func TestIngestGate_NilGateAndDisabledPassThrough(t *testing.T) {
	var gate *IngestGate
	if gate.Evaluate("t", nil, "1") != "" || !gate.Ready() {
		t.Fatal("nil gate must allow everything")
	}
}

func TestIngestGate_OwnerOperatorDeviceHoldApplies(t *testing.T) {
	const imei = "359779090012345"
	h := newGateHarness()
	store := &fakeTelemetryStore{}
	h.ingest.UseTelemetryStore(store)
	_ = h.resolver.Upsert(DeviceIdentity{IMEI: imei, TenantID: "oo", VehicleUUID: "v1", DeviceID: "d1"})
	_ = h.resolver.Upsert(DeviceIdentity{IMEI: "222", TenantID: "oo", DeviceID: "d2", Suspended: true})
	snapshot := snapshotOf(nil, []string{"222"})
	snapshot.OwnerOperators = map[string]struct{}{"oo": {}}
	h.gate.Replace(snapshot, h.clock.now)

	if r := h.send(IngestLocationCommand{IMEI: imei}); !r.Published {
		t.Fatalf("an open owner operator device must report, got %+v", r)
	}
	late := h.clock.now.Add(-time.Hour).Format(time.RFC3339)
	if r := h.send(IngestLocationCommand{IMEI: imei, FixTime: late}); r.SkipReason != "out_of_order" {
		t.Fatalf("late fix stays off the live map, got %+v", r)
	}
	if len(store.samples) != 2 {
		t.Fatalf("both samples must be stored, got %d", len(store.samples))
	}
	kept := store.samples[1]
	if kept.TenantID != "oo" || kept.VehicleID != "v1" || kept.DeviceID != "d1" || kept.IMEI != imei || kept.NoFix {
		t.Fatalf("late fix must be stored as the owner operator's position, got %+v", kept)
	}

	if r := h.send(IngestLocationCommand{IMEI: "222"}); r.SkipReason != SkipDeviceSuspended {
		t.Fatalf("an owner operator's held device must be refused, got %+v", r)
	}
	if len(store.samples) != 2 {
		t.Fatal("a held sample must not be stored")
	}
}

func TestIngestGate_UnlicensedTenantIsRefusedExceptDevicesBeingFitted(t *testing.T) {
	h := newGateHarness()
	store := &fakeTelemetryStore{}
	h.ingest.UseTelemetryStore(store)
	for _, id := range []DeviceIdentity{
		{IMEI: "111", TenantID: "oo", DeviceID: "d1"},
		{IMEI: "222", TenantID: "oo", DeviceID: "d2"},
		{IMEI: "333", TenantID: "ent", DeviceID: "d3"},
		{IMEI: "444", TenantID: "paid", DeviceID: "d4"},
	} {
		_ = h.resolver.Upsert(id)
	}
	snapshot := snapshotOf(nil, nil)
	snapshot.OwnerOperators = map[string]struct{}{"oo": {}}
	snapshot.Unlicensed = map[string]struct{}{"oo": {}, "ent": {}}
	snapshot.InstallingIMEIs = map[string]struct{}{"222": {}}
	h.reload(snapshot)

	for _, imei := range []string{"111", "333"} {
		if r := h.send(IngestLocationCommand{IMEI: imei}); r.SkipReason != SkipTenantUnlicensed {
			t.Fatalf("%s: an unpaid tenant must be refused, got %+v", imei, r)
		}
	}
	if h.metrics.blocked[SkipTenantUnlicensed] != 2 {
		t.Fatalf("blocked counter, got %v", h.metrics.blocked)
	}
	if r := h.send(IngestLocationCommand{IMEI: "222"}); !r.Published {
		t.Fatalf("a device on an open installation job must report, got %+v", r)
	}
	if r := h.send(IngestLocationCommand{IMEI: "444"}); !r.Published {
		t.Fatalf("a licensed tenant must report, got %+v", r)
	}
	if len(store.samples) != 2 {
		t.Fatalf("only the fitted and licensed samples are stored, got %d", len(store.samples))
	}

	snapshot.Unlicensed = map[string]struct{}{}
	h.reload(snapshot)
	if r := h.send(IngestLocationCommand{IMEI: "111"}); !r.Published {
		t.Fatalf("paying reopens ingest on the next reload, got %+v", r)
	}
}

func TestIngestGate_SuspendedOwnerOperatorIsRefused(t *testing.T) {
	const imei = "359779090012345"
	h := newGateHarness()
	store := &fakeTelemetryStore{}
	h.ingest.UseTelemetryStore(store)
	_ = h.resolver.Upsert(DeviceIdentity{IMEI: imei, TenantID: "oo", VehicleUUID: "v1", DeviceID: "d1"})
	snapshot := snapshotOf([]string{"oo"}, nil)
	snapshot.OwnerOperators = map[string]struct{}{"oo": {}}
	h.gate.Replace(snapshot, h.clock.now)

	if r := h.send(IngestLocationCommand{IMEI: imei}); r.SkipReason != SkipTenantSuspended {
		t.Fatalf("an owner operator paused for non-payment must be refused, got %+v", r)
	}
	if len(store.samples) != 0 {
		t.Fatal("a refused sample must not be stored")
	}
}

func TestIngest_UnknownIMEIIsKeptUnmapped(t *testing.T) {
	h := newGateHarness()
	store := &fakeTelemetryStore{}
	h.ingest.UseTelemetryStore(store)
	h.gate.Replace(snapshotOf(nil, nil), h.clock.now)

	if r := h.send(IngestLocationCommand{IMEI: "999"}); r.SkipReason != SkipUnknownDevice {
		t.Fatalf("got %+v", r)
	}
	if len(store.samples) != 1 || store.samples[0].TenantID != UnmappedTenantID || store.samples[0].IMEI != "999" {
		t.Fatalf("unknown IMEI's sample must be kept unmapped, got %+v", store.samples)
	}
}

func TestIngestGate_RefusedTenantRaisesNoAlarm(t *testing.T) {
	clock := &gateClock{now: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)}
	gate := NewIngestGate(&fakeSeen{}, &fakeGateMetrics{blocked: map[string]int{}}, clock, logger.New("test"))
	gate.MarkTenant("t1", true)
	publisher := &alarmTrackingPublisher{}
	ingest := NewIngestLocationUseCase(publisher, &fakeLatestLocationRepository{}, clock,
		fixedTrackingIDGenerator{value: "evt-1"}, "default", &fakeLocationHistoryRepository{},
		TelemetryConfig{}, nil, nil).WithGate(gate)

	r, err := ingest.Execute(context.Background(), IngestLocationCommand{
		TenantID: "t1", VehicleID: "v1", DeviceID: "d1", Latitude: 6.5, Longitude: 3.4, NoFix: true, Alarm: "sos",
	})
	if err != nil || r.SkipReason != SkipTenantSuspended {
		t.Fatalf("expected %s, got %+v err=%v", SkipTenantSuspended, r, err)
	}
	if len(publisher.alarms) != 0 {
		t.Fatal("a refused tenant's alarm must not be raised")
	}
}
