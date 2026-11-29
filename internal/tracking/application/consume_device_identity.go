package application

import (
	"context"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/pkg/eventbus"
)

// ConsumeDeviceIdentityUseCase keeps the IMEI resolver cache in sync with fleet's
// device-identity events (subject tm.*.device.identity.changed).
type ConsumeDeviceIdentityUseCase struct {
	resolver IMEIResolver
	log      *slog.Logger
	quiet    *Quarantine
	source   IdentitySource
}

func NewConsumeDeviceIdentityUseCase(resolver IMEIResolver, log *slog.Logger) *ConsumeDeviceIdentityUseCase {
	return &ConsumeDeviceIdentityUseCase{resolver: resolver, log: log}
}

func (u *ConsumeDeviceIdentityUseCase) WithQuarantine(quarantine *Quarantine) *ConsumeDeviceIdentityUseCase {
	u.quiet = quarantine
	return u
}

func (u *ConsumeDeviceIdentityUseCase) WithIdentitySource(source IdentitySource) *ConsumeDeviceIdentityUseCase {
	u.source = source
	return u
}

func (u *ConsumeDeviceIdentityUseCase) Handle(ctx context.Context, envelope eventbus.EventEnvelope) error {
	imei, _ := envelope.Data["imei"].(string)
	imei = strings.TrimSpace(imei)
	if imei == "" {
		u.log.Warn("device_identity_missing_imei", "tenant", envelope.TenantID)
		return nil
	}

	action, _ := envelope.Data["action"].(string)
	deviceID, _ := envelope.Data["device_id"].(string)
	existing, err := u.resolver.Resolve(imei)
	if err != nil {
		return err
	}
	if existing != nil && existing.TenantID != envelope.TenantID {
		candidate := DeviceIdentity{IMEI: imei, TenantID: envelope.TenantID, DeviceID: strings.TrimSpace(deviceID)}
		if u.source != nil && action != "deleted" && action != "decommissioned" && stockAllocation(*existing, candidate) {
			// The event prompts a refresh; only a current, authenticated Fleet
			// lookup can authorize a change to the cached owner.
			confirmed, lookupErr := u.source.Lookup(ctx, imei)
			if lookupErr != nil {
				return lookupErr
			}
			if confirmed != nil && confirmed.TenantID == candidate.TenantID && stockAllocation(*existing, *confirmed) {
				confirmed.Suspended = existing.Suspended || confirmed.Suspended
				u.quiet.Clear(ctx, imei)
				return u.resolver.Upsert(*confirmed)
			}
		}
		u.log.Warn("device_identity_imei_conflict", "imei", imei, "event_tenant", envelope.TenantID, "cached_tenant", existing.TenantID)
		return nil
	}

	switch action {
	case "decommissioned", "deleted":
		return u.resolver.Evict(imei)
	default:
		u.quiet.Clear(context.Background(), imei)
		// vehicle_id may be null/absent (device registered but unassigned) — that
		// is fine, ingest falls back to IMEI keying until a vehicle is attached.
		vehicleID, _ := envelope.Data["vehicle_id"].(string)
		suspended, _ := envelope.Data["suspended"].(bool)
		return u.resolver.Upsert(DeviceIdentity{
			Suspended:   suspended,
			IMEI:        imei,
			TenantID:    envelope.TenantID,
			VehicleUUID: strings.TrimSpace(vehicleID),
			DeviceID:    strings.TrimSpace(deviceID),
		})
	}
}
