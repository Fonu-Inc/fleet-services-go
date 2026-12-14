package httpx

import (
	"context"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

// AccessRefusedSubject feeds auth's per-IP record for automatic IP blocking.
const AccessRefusedSubject = "tm.system.access.refused"

func RefusalPublisher(bus eventbus.EventBus, service string) RefusalReporter {
	return func(refusal Refusal) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err := bus.Publish(ctx, AccessRefusedSubject, eventbus.EventEnvelope{
				Type:       "access.refused",
				Version:    1,
				OccurredAt: time.Now().UTC(),
				TenantID:   identity.SystemTenantID,
				Data: map[string]any{
					"service": service,
					"method":  refusal.Method,
					"path":    refusal.Path,
					"ip":      refusal.IP,
					"caller":  refusal.Audience,
					"reason":  refusal.Reason,
				},
			})
			if err != nil {
				slog.Default().Warn("access_refusal_publish_failed", "path", refusal.Path, "error", err.Error())
			}
		}()
	}
}
