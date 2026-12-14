package identity

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/truckmoov/services-go/pkg/eventbus"
)

type capturingBus struct {
	eventbus.EventBus
	handler eventbus.Handler
}

func (b *capturingBus) SubscribeEveryInstance(_ string, handler eventbus.Handler) (eventbus.Subscription, error) {
	b.handler = handler
	return nil, nil
}

func TestFollowChangesOnlyTrustsSignedAnnouncements(t *testing.T) {
	const secret = "bus-secret"
	client := NewAccessClient("http://auth", nil)
	bus := &capturingBus{}
	client.FollowChanges(bus, secret, eventbus.VerifyOptions{}, slog.Default())

	announce := func(sign bool) {
		e := eventbus.EventEnvelope{ID: "evt-1", Type: "access.changed", TenantID: "system", Subject: AccessChangedSubject, Data: map[string]any{"all": true}}
		if sign {
			sig, err := eventbus.BusSignature(secret, AccessChangedSubject, e)
			if err != nil {
				t.Fatal(err)
			}
			e.BusSignature = sig
		}
		_ = bus.handler(context.Background(), e)
	}

	client.cache["u1"] = cachedAccess{lookup: AccessFound, at: time.Now()}
	announce(false)
	if _, kept := client.cache["u1"]; !kept {
		t.Fatal("an unsigned announcement flushed the cache")
	}
	announce(true)
	if len(client.cache) != 0 {
		t.Fatal("a signed announcement did not flush the cache")
	}
}
