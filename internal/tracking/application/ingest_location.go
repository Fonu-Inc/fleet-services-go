package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/domain"
)

const (
	maxFixClockSkew = 10 * time.Minute

	// UnmappedTenantID holds samples from an IMEI no fleet device claims, kept by IMEI for tracing later.
	UnmappedTenantID = "unmapped"
)

var (
	ErrIdentityUnavailable = errors.New("device identity lookup unavailable")
	ErrIngestUnavailable   = errors.New("location storage unavailable")
	ErrInvalidFixTime      = errors.New("fix_time must be RFC3339")
)

type IngestLocationCommand struct {
	TenantID        string
	VehicleID       string
	DeviceID        string
	IMEI            string
	Latitude        float64
	Longitude       float64
	SpeedKPH        *float64
	Heading         *float64
	AccuracyM       *float64
	BatteryLevel    *float64
	SignalStrength  *float64
	FuelLevel       *float64
	EngineOn        *bool
	ExternalPower   *bool
	FirmwareVersion string
	BatteryVoltage  *float64
	PowerVoltage    *float64
	OdometerM       *float64
	// DistanceM is the server-computed distance the device has covered (Traccar totalDistance), not the vehicle odometer.
	DistanceM        *float64
	Satellites       *float64
	ICCID            string
	Alarm            string
	NoFix            bool
	VendorReceivedAt string
	Protocol         string
	FixTime          string
	// VendorPositionID catches a re-delivered fix even when its fix_time is missing or malformed.
	VendorPositionID string
}

type IngestLocationResult struct {
	Published  bool   `json:"published"`
	Subject    string `json:"subject,omitempty"`
	EventID    string `json:"event_id,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
}

type IngestLocationUseCase struct {
	publisher      TrackingEventPublisher
	locationStore  LatestLocationRepository
	clock          Clock
	idGenerator    IDGenerator
	defaultTenant  string
	historyStore   LocationHistoryRepository
	telemetry      TelemetryConfig
	resolver       IMEIResolver
	telemetryStore swap[TelemetryStore]
	gate           *IngestGate
	rate           *MessageRate
	quarantine     *Quarantine
	warmup         *Warmup
	idMetrics      IdentityMetrics
	roadMatch      *RoadMatchService
	// lastFix (tenant|vehicle -> time.Time) skips a Redis GET for out-of-order checks under flood.
	lastFix sync.Map
}

func NewIngestLocationUseCase(
	publisher TrackingEventPublisher,
	locationStore LatestLocationRepository,
	clock Clock,
	idGenerator IDGenerator,
	defaultTenant string,
	historyStore LocationHistoryRepository,
	telemetry TelemetryConfig,
	resolver IMEIResolver,
	telemetryStore TelemetryStore,
) *IngestLocationUseCase {
	u := &IngestLocationUseCase{
		publisher:     publisher,
		locationStore: locationStore,
		clock:         clock,
		idGenerator:   idGenerator,
		defaultTenant: defaultTenant,
		historyStore:  historyStore,
		telemetry:     telemetry,
		resolver:      resolver,
	}
	u.UseTelemetryStore(telemetryStore)
	return u
}

func (u *IngestLocationUseCase) UseTelemetryStore(store TelemetryStore) {
	u.telemetryStore.set(store)
}

func (u *IngestLocationUseCase) WithGate(gate *IngestGate) *IngestLocationUseCase {
	u.gate = gate
	return u
}

func (u *IngestLocationUseCase) WithMessageRate(rate *MessageRate) *IngestLocationUseCase {
	u.rate = rate
	return u
}

func (u *IngestLocationUseCase) WithQuarantine(quarantine *Quarantine) *IngestLocationUseCase {
	u.quarantine = quarantine
	return u
}

func (u *IngestLocationUseCase) WithWarmup(warmup *Warmup) *IngestLocationUseCase {
	u.warmup = warmup
	return u
}

func (u *IngestLocationUseCase) WithIdentityMetrics(metrics IdentityMetrics) *IngestLocationUseCase {
	u.idMetrics = metrics
	return u
}

func (u *IngestLocationUseCase) WithRoadMatching(roadMatch *RoadMatchService) *IngestLocationUseCase {
	u.roadMatch = roadMatch
	return u
}

func skipped(reason string) (IngestLocationResult, error) {
	return IngestLocationResult{Skipped: true, SkipReason: reason}, nil
}

func (u *IngestLocationUseCase) Execute(ctx context.Context, command IngestLocationCommand) (IngestLocationResult, error) {
	if !u.warmup.Ready() {
		return IngestLocationResult{}, ErrWarmingUp
	}
	resolved := u.resolveIdentity(command)
	if resolved.lookupErr != nil {
		return IngestLocationResult{}, fmt.Errorf("%w: %v", ErrIdentityUnavailable, resolved.lookupErr)
	}
	if drop, reason := u.screen(ctx, command, resolved); drop {
		if reason == SkipUnknownDevice {
			u.keepRejected(ctx, command, resolvedIdentity{tenantID: UnmappedTenantID, vehicleID: command.IMEI, deviceID: command.IMEI}, true)
		}
		return skipped(reason)
	}
	// An owner operator's sample is stored even when the live map refuses it.
	owner := u.gate.OwnerOperator(resolved.tenantID)

	fixTime := command.FixTime
	if fixTime == "" {
		fixTime = u.clock.Now().UTC().Format(time.RFC3339)
	}
	parsedFix, err := time.Parse(time.RFC3339, fixTime)
	if err != nil {
		return IngestLocationResult{}, ErrInvalidFixTime
	}

	if command.NoFix {
		if err := u.publishHeartbeat(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		if err := u.raiseSkippedAlarm(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		u.saveSample(ctx, command, resolved, parsedFix, u.clock.Now(), "")
		return skipped("no_gps_fix")
	}
	// A fix dated ahead of now (GPS week rollover, bad RTC) would win every newest-wins comparison downstream.
	if parsedFix.After(u.clock.Now().Add(maxFixClockSkew)) {
		if owner {
			u.keepRejected(ctx, command, resolved, false)
		}
		return skipped("future_fix")
	}

	lastKey := resolved.tenantID + "|" + resolved.vehicleID
	prev, outOfOrder := u.previousFix(command, resolved, lastKey, parsedFix)
	if outOfOrder {
		if err := u.publishHeartbeat(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		if err := u.raiseSkippedAlarm(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		if owner {
			u.keepRejected(ctx, command, resolved, true)
		}
		return skipped("out_of_order")
	}
	if command.VendorPositionID != "" && prev != nil && prev.VendorPositionID == command.VendorPositionID {
		return skipped("duplicate_vendor_position")
	}
	if r := applyTelemetryFilter(u.telemetry, prev, command, parsedFix); r.skip {
		slog.Debug("ingest_filtered", "reason", r.reason, "tenant", resolved.tenantID, "device", resolved.deviceID)
		// A packet we refuse as a position still proves the tracker is connected.
		if err := u.publishHeartbeat(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		if err := u.raiseSkippedAlarm(ctx, command, resolved); err != nil {
			return IngestLocationResult{}, err
		}
		if owner {
			// A late fix is a real one (a buffered trip); the rest are kept as no_fix.
			u.keepRejected(ctx, command, resolved, r.reason == "out_of_order")
		}
		return skipped(r.reason)
	}

	receivedAt, _ := vendorReceivedAt(command)
	update, err := domain.NewLocationUpdate(domain.LocationUpdate{
		EventID:          u.idGenerator.New("evt"),
		OccurredAt:       u.clock.Now(),
		TenantID:         resolved.tenantID,
		VehicleID:        resolved.vehicleID,
		DeviceID:         resolved.deviceID,
		IMEI:             command.IMEI,
		Latitude:         command.Latitude,
		Longitude:        command.Longitude,
		SpeedKPH:         command.SpeedKPH,
		Heading:          command.Heading,
		AccuracyM:        command.AccuracyM,
		FixTimeRFC:       fixTime,
		Protocol:         command.Protocol,
		Alarm:            command.Alarm,
		SignalStrength:   command.SignalStrength,
		BatteryLevel:     command.BatteryLevel,
		FuelLevel:        FuelPercent(command.FuelLevel),
		OdometerM:        command.OdometerM,
		VendorPositionID: command.VendorPositionID,
		ReceivedAt:       receivedAt,
	})
	if err != nil {
		return IngestLocationResult{}, fmt.Errorf("build location event: %w", err)
	}
	if err := u.publishAndStore(ctx, command, update); err != nil {
		return IngestLocationResult{}, err
	}
	u.lastFix.Store(lastKey, parsedFix)
	u.saveSample(ctx, command, resolved, parsedFix, update.OccurredAt, update.EventID)
	u.rate.Record(u.clock.Now())
	if u.roadMatch != nil {
		u.roadMatch.Submit(update)
	}
	return IngestLocationResult{Published: true, Subject: update.Subject(), EventID: update.EventID}, nil
}

// previousFix reads the stored fix only when a check needs it; otherwise the
// pod-local stamp catches obvious out-of-order fixes without a Redis GET.
func (u *IngestLocationUseCase) previousFix(command IngestLocationCommand, resolved resolvedIdentity, lastKey string, fix time.Time) (*LatestLocation, bool) {
	needPrev := command.VendorPositionID != "" || u.telemetry.MaxSpeedKPH > 0
	if !needPrev {
		last, ok := u.lastFix.Load(lastKey)
		if lastTime, isTime := last.(time.Time); ok && isTime && !fix.After(lastTime) {
			return nil, true
		}
		return nil, false
	}
	prev, err := u.locationStore.Get(resolved.tenantID, resolved.vehicleID)
	if err != nil {
		slog.Warn("latest_location_read_failed", "tenant", resolved.tenantID, "vehicle", resolved.vehicleID, "error", err)
		return nil, false
	}
	// One saved before future fixes were dropped must not hold back real ones.
	if prev != nil {
		if prevFix, err := time.Parse(time.RFC3339, prev.FixTimeRFC); err == nil && prevFix.After(u.clock.Now().Add(maxFixClockSkew)) {
			return nil, false
		}
	}
	return prev, false
}
