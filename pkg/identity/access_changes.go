package identity

import (
	"context"
	"log/slog"

	"github.com/truckmoov/services-go/pkg/eventbus"
)

// Announcements are verified so that only auth can flush the cache.
func (c *AccessClient) FollowChanges(bus eventbus.EventBus, signingSecret string, opts eventbus.VerifyOptions, log *slog.Logger) {
	broadcaster, ok := bus.(eventbus.Broadcaster)
	if !ok {
		return
	}
	changed := func(_ context.Context, e eventbus.EventEnvelope) error {
		c.Changed(e.Data)
		return nil
	}
	if _, err := broadcaster.SubscribeEveryInstance(AccessChangedSubject, eventbus.Verified(changed, signingSecret, opts, log)); err != nil {
		log.Warn("access_changed_subscribe_failed", "error", err.Error())
	}
}
