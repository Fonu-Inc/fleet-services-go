package application

import (
	"context"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/pkg/eventbus"
)

type ConsumeSIMChangedUseCase struct {
	resolver SIMResolver
	log      *slog.Logger
}

func NewConsumeSIMChangedUseCase(resolver SIMResolver, log *slog.Logger) *ConsumeSIMChangedUseCase {
	return &ConsumeSIMChangedUseCase{resolver: resolver, log: log}
}

func (u *ConsumeSIMChangedUseCase) Handle(_ context.Context, envelope eventbus.EventEnvelope) error {
	tenantID := strings.TrimSpace(envelope.TenantID)
	if tenantID == "" {
		u.log.Warn("sim_changed_missing_tenant")
		return nil
	}
	deviceID, _ := envelope.Data["device_id"].(string)
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		u.log.Warn("sim_changed_missing_device_id", "tenant", tenantID)
		return nil
	}

	action, _ := envelope.Data["action"].(string)
	switch action {
	case "unassigned", "deleted":
		return u.resolver.Evict(tenantID, deviceID)
	default:
		return u.resolver.Upsert(DeviceSIM{
			TenantID:    tenantID,
			DeviceID:    deviceID,
			ICCID:       eventString(envelope.Data, "iccid"),
			MSISDN:      eventString(envelope.Data, "msisdn"),
			Carrier:     eventString(envelope.Data, "carrier"),
			Plan:        eventString(envelope.Data, "plan"),
			Status:      eventString(envelope.Data, "status"),
			DataUsageMB: eventFloat(envelope.Data, "data_usage_mb"),
			DataLimitMB: eventFloat(envelope.Data, "data_limit_mb"),
			ExpiryDate:  eventString(envelope.Data, "expiry_date"),
		})
	}
}

func eventString(data map[string]any, key string) string {
	s, _ := data[key].(string)
	return strings.TrimSpace(s)
}

func eventFloat(data map[string]any, key string) float64 {
	f, _ := data[key].(float64)
	return f
}
