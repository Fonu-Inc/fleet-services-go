package main

import (
	"context"
	"log/slog"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

type subscriber struct {
	bus eventbus.EventBus
	cfg config.Config
	log *slog.Logger
}

func (s subscriber) verified(handler eventbus.Handler) eventbus.Handler {
	return eventbus.Verified(handler, s.cfg.EventSigningSecret, eventbus.VerifyOptions{AcceptUnsigned: s.cfg.EventAcceptUnsigned}, s.log)
}

func (s subscriber) durable(ctx context.Context, subject, durable, failureEvent string, handler eventbus.Handler) {
	if _, err := s.bus.Subscribe(ctx, subject, durable, s.verified(handler)); err != nil {
		s.log.Warn(failureEvent, "error", err.Error())
	}
}

func (s subscriber) tenantSuspension(consumer *application.ConsumeTenantSuspensionUseCase) {
	broadcaster, ok := s.bus.(eventbus.Broadcaster)
	if !ok {
		s.log.Warn("tenant_suspension_events_unavailable", "detail", "event bus cannot fan out; relying on periodic reload")
		return
	}
	if _, err := broadcaster.SubscribeEveryInstance("tm.*.tenant.suspended", s.verified(consumer.HandleSuspended)); err != nil {
		s.log.Warn("tenant_suspended_subscribe_failed", "error", err.Error())
	}
	if _, err := broadcaster.SubscribeEveryInstance("tm.*.tenant.reinstated", s.verified(consumer.HandleReinstated)); err != nil {
		s.log.Warn("tenant_reinstated_subscribe_failed", "error", err.Error())
	}
}

func (s subscriber) accessChanged(client *identity.AccessClient) {
	broadcaster, ok := s.bus.(eventbus.Broadcaster)
	if !ok {
		return
	}
	if _, err := broadcaster.SubscribeEveryInstance(identity.AccessChangedSubject, func(_ context.Context, e eventbus.EventEnvelope) error {
		client.Changed(e.Data)
		return nil
	}); err != nil {
		s.log.Warn("access_changed_subscribe_failed", "error", err.Error())
	}
}
