package eventbus

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nats-io/nats.go"
)

func (b *natsEventBus) Subscribe(_ context.Context, subject, durable string, handler Handler) (Subscription, error) {
	if b.notificationActive && IsNotificationSubject(subject) {
		return b.subscribeNotification(subject, durable, handler)
	}
	sub, err := b.js.QueueSubscribe(subject, durable, b.deliver(subject, handler),
		nats.Durable(durable),
		nats.ManualAck(),
		nats.AckExplicit(),
		nats.DeliverNew(),
	)
	if err != nil {
		return nil, fmt.Errorf("subscribe to %s: %w", subject, err)
	}
	b.log.Info("event_subscription_ready", "subject", subject, "durable", durable)
	return sub, nil
}

// subscribeNotification reads the work-queue stream from its first message,
// and drains the durable left on the main stream from before the split. Each
// message lives in one stream only, so nothing is sent twice.
func (b *natsEventBus) subscribeNotification(subject, durable string, handler Handler) (Subscription, error) {
	sub, err := b.js.QueueSubscribe(subject, durable, b.deliver(subject, handler),
		nats.BindStream(b.notification.Name),
		nats.Durable(durable),
		nats.ManualAck(),
		nats.AckExplicit(),
		nats.DeliverAll(),
	)
	if err != nil {
		return nil, fmt.Errorf("subscribe to %s: %w", subject, err)
	}
	subs := multiSubscription{sub}
	if legacy := b.drainLegacy(subject, durable, handler); legacy != nil {
		subs = append(subs, legacy)
	}
	b.log.Info("event_subscription_ready", "subject", subject, "durable", durable, "stream", b.notification.Name)
	return subs, nil
}

// drainLegacy deletes the pre-split durable once it is empty.
func (b *natsEventBus) drainLegacy(subject, durable string, handler Handler) Subscription {
	info, err := b.js.ConsumerInfo(b.streamName, durable)
	if err != nil {
		return nil
	}
	if info.NumPending == 0 && info.NumAckPending == 0 {
		if err := b.js.DeleteConsumer(b.streamName, durable); err != nil {
			b.log.Warn("legacy_consumer_delete_failed", "stream", b.streamName, "durable", durable, "error", err.Error())
		} else {
			b.log.Info("legacy_consumer_deleted", "stream", b.streamName, "durable", durable)
		}
		return nil
	}
	sub, err := b.js.QueueSubscribe(subject, durable, b.deliver(subject, handler),
		nats.Bind(b.streamName, durable),
		nats.ManualAck(),
	)
	if err != nil {
		b.log.Error("legacy_consumer_drain_failed", "stream", b.streamName, "durable", durable, "pending", info.NumPending, "error", err.Error())
		return nil
	}
	b.log.Info("legacy_consumer_draining", "stream", b.streamName, "durable", durable, "pending", info.NumPending)
	return sub
}

func (b *natsEventBus) deliver(subject string, handler Handler) nats.MsgHandler {
	return func(msg *nats.Msg) {
		envelope, ok := b.decode(msg)
		if !ok {
			b.ack(msg, subject)
			return
		}
		if handleErr := handler(context.Background(), envelope); handleErr != nil {
			b.log.Warn("event_handler_failed", "error", handleErr.Error(), "subject", subject)
			retryOrTerminate(msg, b.log, subject, func(attempts uint64) error {
				return b.deadLetter(msg.Subject, envelope, attempts, handleErr)
			})
			return
		}
		b.ack(msg, subject)
	}
}

func (b *natsEventBus) SubscribeEveryInstance(subject string, handler Handler) (Subscription, error) {
	sub, err := b.nc.Subscribe(subject, func(msg *nats.Msg) {
		envelope, ok := b.decode(msg)
		if !ok {
			return
		}
		if handleErr := handler(context.Background(), envelope); handleErr != nil {
			b.log.Warn("event_handler_failed", "error", handleErr.Error(), "subject", subject)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("subscribe to %s: %w", subject, err)
	}
	return sub, nil
}

// decode drops a payload that is not an envelope: redelivering it cannot help.
func (b *natsEventBus) decode(msg *nats.Msg) (EventEnvelope, bool) {
	var envelope EventEnvelope
	if err := json.Unmarshal(msg.Data, &envelope); err != nil {
		b.log.Warn("event_unmarshal_failed", "subject", msg.Subject, "error", err.Error())
		return EventEnvelope{}, false
	}
	envelope.Subject = msg.Subject
	return envelope, true
}

// ack failures are logged only: the broker redelivers and handlers dedupe by id.
func (b *natsEventBus) ack(msg *nats.Msg, subject string) {
	if err := msg.Ack(); err != nil {
		b.log.Warn("event_ack_failed", "subject", subject, "error", err.Error())
	}
}
