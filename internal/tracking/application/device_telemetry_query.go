package application

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const telemetryWindow = 24 * time.Hour

const reconnectWindow = 7 * 24 * time.Hour

type DeviceOverview struct {
	DeviceID        string     `json:"device_id"`
	VehicleID       string     `json:"vehicle_id,omitempty"`
	IMEI            string     `json:"imei,omitempty"`
	Health          string     `json:"health"`
	LastSeen        string     `json:"last_seen,omitempty"`
	SignalStrength  *float64   `json:"signal_strength,omitempty"`
	BatteryLevel    *float64   `json:"battery_level,omitempty"`
	Latitude        *float64   `json:"latitude,omitempty"`
	Longitude       *float64   `json:"longitude,omitempty"`
	FirmwareVersion string     `json:"firmware_version,omitempty"`
	SIM             *DeviceSIM `json:"sim,omitempty"`
}

type HeartbeatConfig struct {
	ExpectedIntervalSeconds *float64 `json:"expected_interval_seconds,omitempty"`
	OnlineThresholdSeconds  int      `json:"online_threshold_seconds"`
	OfflineThresholdSeconds int      `json:"offline_threshold_seconds"`
}

// HealthCheck.AtLeast means the health held since before the look-back window, so At is a lower bound.
type HealthCheck struct {
	At      string `json:"at,omitempty"`
	Result  string `json:"result"`
	AtLeast bool   `json:"at_least,omitempty"`
}

type DeviceConnectivity struct {
	DeviceID                 string          `json:"device_id"`
	Health                   string          `json:"health"`
	LastContact              string          `json:"last_contact,omitempty"`
	LastTelemetry            string          `json:"last_telemetry,omitempty"`
	SecondsSinceContact      *float64        `json:"seconds_since_contact,omitempty"`
	StatusTimeoutSeconds     int             `json:"status_timeout_seconds"`
	ReportingIntervalSeconds *float64        `json:"reporting_interval_seconds,omitempty"`
	SampleCount24h           int             `json:"sample_count_24h"`
	Heartbeat                HeartbeatConfig `json:"heartbeat"`
	LastHealthCheck          HealthCheck     `json:"last_health_check"`
}

type DeviceTelemetry struct {
	DeviceID   string              `json:"device_id"`
	Latest     *TelemetrySample    `json:"latest,omitempty"`
	History    []TelemetrySample   `json:"history"`
	Aggregates TelemetryAggregates `json:"aggregates_24h"`
}

type DeviceFirmware struct {
	DeviceID                 string           `json:"device_id"`
	CurrentVersion           string           `json:"current_version,omitempty"`
	Protocol                 string           `json:"protocol,omitempty"`
	History                  []FirmwareReport `json:"history"`
	ReportingIntervalSeconds *float64         `json:"reporting_interval_seconds,omitempty"`
}

type DeviceTelemetryQueryUseCase struct {
	store                TelemetryStore
	clock                Clock
	statusTimeoutSeconds int
	simResolver          SIMResolver
}

func NewDeviceTelemetryQueryUseCase(store TelemetryStore, clock Clock, statusTimeoutSeconds int, simResolver SIMResolver) *DeviceTelemetryQueryUseCase {
	return &DeviceTelemetryQueryUseCase{store: store, clock: clock, statusTimeoutSeconds: statusTimeoutSeconds, simResolver: simResolver}
}

func (u *DeviceTelemetryQueryUseCase) VehicleOf(ctx context.Context, tenantID, deviceID string) (string, bool, error) {
	if u.store == nil {
		return "", false, nil
	}
	latest, ok, err := u.store.LatestSample(ctx, tenantID, deviceID)
	if err != nil || !ok {
		return "", false, err
	}
	return latest.VehicleID, true, nil
}

func (u *DeviceTelemetryQueryUseCase) Overview(ctx context.Context, tenantID, deviceID string) (DeviceOverview, error) {
	view := DeviceOverview{DeviceID: deviceID, Health: string(DeviceHealthUnknown)}
	if u.simResolver != nil {
		sim, err := u.simResolver.Resolve(tenantID, deviceID)
		if err != nil {
			slog.Warn("device_sim_read_failed", "tenant", tenantID, "device", deviceID, "error", err)
		} else {
			view.SIM = sim
		}
	}
	if u.store == nil {
		return view, nil
	}
	latest, ok, err := u.store.LatestSample(ctx, tenantID, deviceID)
	if err != nil {
		return DeviceOverview{}, err
	}
	if !ok {
		return view, nil
	}
	view.VehicleID = latest.VehicleID
	view.IMEI = latest.IMEI
	view.LastSeen = latest.ObservedAt.UTC().Format(time.RFC3339)
	view.SignalStrength = latest.SignalStrength
	view.BatteryLevel = latest.BatteryLevel
	view.FirmwareVersion = latest.FirmwareVersion
	if !latest.NoFix {
		lat, lng := latest.Latitude, latest.Longitude
		view.Latitude = &lat
		view.Longitude = &lng
	}
	view.Health = string(DeriveHealth(latest.ObservedAt, u.clock.Now(), u.statusTimeoutSeconds))
	return view, nil
}

func (u *DeviceTelemetryQueryUseCase) Connectivity(ctx context.Context, tenantID, deviceID string) (DeviceConnectivity, error) {
	view := DeviceConnectivity{
		DeviceID:             deviceID,
		Health:               string(DeviceHealthUnknown),
		StatusTimeoutSeconds: u.statusTimeoutSeconds,
	}
	if u.store == nil {
		return view, nil
	}
	now := u.clock.Now()
	latest, ok, err := u.store.LatestSample(ctx, tenantID, deviceID)
	if err != nil {
		return DeviceConnectivity{}, err
	}
	if ok {
		view.LastContact = latest.ObservedAt.UTC().Format(time.RFC3339)
		secs := now.Sub(latest.ObservedAt).Seconds()
		view.SecondsSinceContact = &secs
		view.Health = string(DeriveHealth(latest.ObservedAt, now, u.statusTimeoutSeconds))
	}
	view.LastHealthCheck = HealthCheck{Result: view.Health}
	if ok {
		check, err := u.healthChange(ctx, tenantID, deviceID, latest.ObservedAt, now)
		if err != nil {
			return DeviceConnectivity{}, err
		}
		view.LastHealthCheck = check
	}

	agg, err := u.store.Aggregates(ctx, tenantID, deviceID, now.Add(-telemetryWindow), now)
	if err != nil {
		return DeviceConnectivity{}, err
	}
	view.SampleCount24h = agg.SampleCount
	view.ReportingIntervalSeconds = agg.AvgIntervalSeconds
	view.LastTelemetry = view.LastContact

	online, offline := heartbeatThresholds(u.statusTimeoutSeconds)
	view.Heartbeat = HeartbeatConfig{
		ExpectedIntervalSeconds: agg.AvgIntervalSeconds,
		OnlineThresholdSeconds:  online,
		OfflineThresholdSeconds: offline,
	}
	return view, nil
}

// healthChange dates the current health: degraded and offline began when the
// silence crossed a threshold, online at the first report after the last long silence.
func (u *DeviceTelemetryQueryUseCase) healthChange(ctx context.Context, tenantID, deviceID string, lastContact, now time.Time) (HealthCheck, error) {
	online, offline := heartbeatThresholds(u.statusTimeoutSeconds)
	health := DeriveHealth(lastContact, now, u.statusTimeoutSeconds)
	check := HealthCheck{Result: string(health)}
	switch health {
	case DeviceHealthDegraded:
		check.At = lastContact.Add(time.Duration(online) * time.Second).UTC().Format(time.RFC3339)
	case DeviceHealthOffline:
		check.At = lastContact.Add(time.Duration(offline) * time.Second).UTC().Format(time.RFC3339)
	case DeviceHealthOnline:
		store, ok := u.store.(ReconnectStore)
		if !ok {
			return check, nil
		}
		at, found, err := store.LastReconnect(ctx, tenantID, deviceID, now.Add(-reconnectWindow), time.Duration(online)*time.Second)
		if errors.Is(err, errors.ErrUnsupported) {
			return check, nil
		}
		if err != nil {
			return HealthCheck{}, err
		}
		if !at.IsZero() {
			check.At = at.UTC().Format(time.RFC3339)
			check.AtLeast = !found
		}
	}
	return check, nil
}

func heartbeatThresholds(statusTimeoutSeconds int) (online, offline int) {
	if statusTimeoutSeconds <= 0 {
		statusTimeoutSeconds = 600
	}
	return statusTimeoutSeconds, 3 * statusTimeoutSeconds
}

// Telemetry covers the last 24h: averaged per bucket when bucket > 0, else the newest limit samples.
func (u *DeviceTelemetryQueryUseCase) Telemetry(ctx context.Context, tenantID, deviceID string, limit int, bucket time.Duration) (DeviceTelemetry, error) {
	view := DeviceTelemetry{DeviceID: deviceID, History: []TelemetrySample{}}
	if u.store == nil {
		return view, nil
	}
	now := u.clock.Now()
	since := now.Add(-telemetryWindow)

	latest, ok, err := u.store.LatestSample(ctx, tenantID, deviceID)
	if err != nil {
		return DeviceTelemetry{}, err
	}
	if ok {
		view.Latest = latest
	}

	history, err := u.history(ctx, tenantID, deviceID, since, limit, bucket)
	if err != nil {
		return DeviceTelemetry{}, err
	}
	view.History = history

	agg, err := u.store.Aggregates(ctx, tenantID, deviceID, since, now)
	if err != nil {
		return DeviceTelemetry{}, err
	}
	applyDataQuality(&agg, u.statusTimeoutSeconds)
	view.Aggregates = agg
	return view, nil
}

const (
	minTelemetryBucket = time.Minute
	maxTelemetryBucket = time.Hour
)

func (u *DeviceTelemetryQueryUseCase) history(ctx context.Context, tenantID, deviceID string, since time.Time, limit int, bucket time.Duration) ([]TelemetrySample, error) {
	if store, ok := u.store.(BucketedTelemetryStore); ok && bucket > 0 {
		bucket = min(max(bucket, minTelemetryBucket), maxTelemetryBucket)
		samples, err := store.BucketedHistory(ctx, tenantID, deviceID, since, bucket)
		if !errors.Is(err, errors.ErrUnsupported) {
			return samples, err
		}
	}
	return u.store.SampleHistory(ctx, tenantID, deviceID, since, limit)
}

func (u *DeviceTelemetryQueryUseCase) Firmware(ctx context.Context, tenantID, deviceID string) (DeviceFirmware, error) {
	view := DeviceFirmware{DeviceID: deviceID, History: []FirmwareReport{}}
	if u.store == nil {
		return view, nil
	}
	now := u.clock.Now()

	latest, ok, err := u.store.LatestSample(ctx, tenantID, deviceID)
	if err != nil {
		return DeviceFirmware{}, err
	}
	if ok {
		view.CurrentVersion = latest.FirmwareVersion
		view.Protocol = latest.Protocol
	}

	history, err := u.store.FirmwareHistory(ctx, tenantID, deviceID)
	if err != nil {
		return DeviceFirmware{}, err
	}
	view.History = history

	agg, err := u.store.Aggregates(ctx, tenantID, deviceID, now.Add(-telemetryWindow), now)
	if err != nil {
		return DeviceFirmware{}, err
	}
	view.ReportingIntervalSeconds = agg.AvgIntervalSeconds
	return view, nil
}

// applyDataQuality is received vs expected heartbeats, one expected per status timeout.
func applyDataQuality(agg *TelemetryAggregates, statusTimeoutSeconds int) {
	if statusTimeoutSeconds <= 0 {
		return
	}
	expected := telemetryWindow.Seconds() / float64(statusTimeoutSeconds)
	pct := float64(agg.SampleCount) / expected * 100
	if pct > 100 {
		pct = 100
	}
	agg.DataQualityPct = &pct
}
