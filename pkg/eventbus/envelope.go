package eventbus

import (
	"context"
	"time"
)

type EventEnvelope struct {
	ID            string         `json:"id"`
	Type          string         `json:"type"`
	Version       int            `json:"version"`
	OccurredAt    time.Time      `json:"occurred_at"`
	TenantID      string         `json:"tenant_id"`
	CorrelationID string         `json:"correlation_id,omitempty"`
	Actor         map[string]any `json:"actor,omitempty"`
	Data          map[string]any `json:"data"`
	Signature     string         `json:"sig,omitempty"`
	BusSignature  string         `json:"bsig,omitempty"`
	// Subject is set on receipt from the broker, never read from the payload.
	Subject string `json:"-"`
}

type Handler func(ctx context.Context, envelope EventEnvelope) error

type Subscription interface {
	Unsubscribe() error
}

type EventBus interface {
	Publish(ctx context.Context, subject string, envelope EventEnvelope) error
	Subscribe(ctx context.Context, subject, durable string, handler Handler) (Subscription, error)
	Ping(ctx context.Context) error
	Close() error
}

// Broadcaster delivers to every running instance and keeps nothing for one
// that was down: for dropping in-memory caches, not for work that must happen once.
type Broadcaster interface {
	SubscribeEveryInstance(subject string, handler Handler) (Subscription, error)
}
