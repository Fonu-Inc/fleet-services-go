package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
)

type IngestPublishWait string

const (
	IngestPublishWaitAck   IngestPublishWait = "ack"
	IngestPublishWaitFlush IngestPublishWait = "flush"
	IngestPublishWaitNone  IngestPublishWait = "none"
)

func WithIngestPublishWait(wait IngestPublishWait) Option {
	return func(b *natsEventBus) {
		switch wait {
		case IngestPublishWaitAck, IngestPublishWaitFlush, IngestPublishWaitNone:
			b.ingestPublishWait = wait
		}
	}
}

func (b *natsEventBus) Publish(ctx context.Context, subject string, envelope EventEnvelope) error {
	ack, err := b.BeginPublish(ctx, subject, envelope)
	if err != nil {
		return err
	}
	return ack()
}

func (b *natsEventBus) BeginPublish(_ context.Context, subject string, envelope EventEnvelope) (func() error, error) {
	future, err := b.publishAsync(subject, envelope)
	if err != nil {
		return nil, err
	}
	b.log.Debug("event_published", "subject", subject, "type", envelope.Type, "tenant_id", envelope.TenantID)
	return func() error { return awaitAck(future) }, nil
}

func (b *natsEventBus) BeginPublishCore(_ context.Context, subject string, envelope EventEnvelope) (func() error, error) {
	if !b.nc.IsConnected() {
		return nil, fmt.Errorf("publish event: %w", nats.ErrConnectionClosed)
	}
	future, err := b.publishAsync(subject, envelope)
	if err != nil {
		return nil, err
	}
	b.log.Debug("event_published", "subject", subject, "type", envelope.Type, "tenant_id", envelope.TenantID, "mode", "js_async", "wait", string(b.ingestPublishWait))
	return func() error {
		switch b.ingestPublishWait {
		case IngestPublishWaitNone:
			return nil
		case IngestPublishWaitAck:
			return awaitAck(future)
		default:
			if err := b.nc.FlushTimeout(100 * time.Millisecond); err != nil {
				return fmt.Errorf("publish event: %w", err)
			}
			return nil
		}
	}, nil
}

func (b *natsEventBus) publishAsync(subject string, envelope EventEnvelope) (nats.PubAckFuture, error) {
	payload, err := json.Marshal(b.sign(subject, envelope))
	if err != nil {
		return nil, fmt.Errorf("marshal event: %w", err)
	}
	future, err := b.js.PublishAsync(subject, payload)
	if err != nil {
		return nil, fmt.Errorf("publish event: %w", err)
	}
	return future, nil
}

// publishAckTimeout stays well under the 30s consumer ack wait: a refused publish never gets an ack,
// and a handler stuck waiting for one is redelivered and repeats its side effects.
var publishAckTimeout = 10 * time.Second

func awaitAck(future nats.PubAckFuture) error {
	select {
	case <-future.Ok():
		return nil
	case err := <-future.Err():
		return fmt.Errorf("publish event: %w", err)
	case <-time.After(publishAckTimeout):
		return fmt.Errorf("publish event: %w", nats.ErrTimeout)
	}
}

// sign never fails the publish: an unsignable event goes out unsigned and verifying consumers refuse it.
func (b *natsEventBus) sign(subject string, envelope EventEnvelope) EventEnvelope {
	envelope.BusSignature = ""
	if b.signingSecret == "" {
		b.warnUnsigned.Do(func() { b.log.Warn("event_signing_secret_unset", "effect", "publishing unsigned events") })
		return envelope
	}
	signature, err := BusSignature(b.signingSecret, subject, envelope)
	if err != nil {
		b.log.Warn("event_unsignable:"+envelope.Type, "subject", subject, "error", err.Error())
		return envelope
	}
	envelope.BusSignature = signature
	return envelope
}
