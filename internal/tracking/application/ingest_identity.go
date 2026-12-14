package application

import (
	"context"
	"fmt"
)

type resolvedIdentity struct {
	tenantID  string
	vehicleID string
	deviceID  string
	known     *DeviceIdentity
	lookupErr error
}

func (u *IngestLocationUseCase) resolveIdentity(command IngestLocationCommand) resolvedIdentity {
	resolved := resolvedIdentity{tenantID: command.TenantID, vehicleID: command.VehicleID, deviceID: command.DeviceID}
	if command.IMEI != "" {
		resolved.deviceID = command.IMEI
		resolved.vehicleID = command.IMEI
		if u.resolver != nil {
			identity, err := u.resolver.Resolve(command.IMEI)
			resolved.lookupErr = err
			if err == nil && identity != nil {
				resolved.known = identity
				resolved.tenantID = identity.TenantID
				if identity.DeviceID != "" {
					resolved.deviceID = identity.DeviceID
				}
				if identity.VehicleUUID != "" {
					resolved.vehicleID = identity.VehicleUUID
				}
			}
		}
	}
	if resolved.tenantID == "" {
		resolved.tenantID = u.defaultTenant
	}
	return resolved
}

// screen quarantines an IMEI nobody registered; it is never accepted.
func (u *IngestLocationUseCase) screen(ctx context.Context, command IngestLocationCommand, resolved resolvedIdentity) (bool, string) {
	reason := u.gate.Evaluate(resolved.tenantID, resolved.known, command.IMEI)
	unknown := command.IMEI != "" && resolved.known == nil
	if unknown && (reason == "" || reason == SkipUnknownDevice) {
		if u.quarantine.IsBlocked(command.IMEI) {
			return true, SkipBlocked
		}
		u.quarantine.Observe(ctx, command.IMEI)
		if u.idMetrics != nil {
			u.idMetrics.Quarantined()
		}
		return true, SkipUnknownDevice
	}
	return reason != "", reason
}

func (u *IngestLocationUseCase) ResolveDevice(imei string) (*DeviceIdentity, error) {
	if u.resolver == nil {
		return nil, nil
	}
	identity, err := u.resolver.Resolve(imei)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIdentityUnavailable, err)
	}
	return identity, nil
}
