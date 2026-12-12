package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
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
	// Subject is where the broker delivered the event. Set on receipt, never
	// read from the payload.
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

// IngestPublishWait controls how long BeginPublishCore waits after handing a
// location event to JetStream. "ack" waits for the durable PubAck, "flush"
// waits for the server to accept the bytes, and "none" returns as soon as the
// async publish is queued. Under a GPS flood the wait is pure added p98; the
// event is still published either way.
type IngestPublishWait string

const (
	IngestPublishWaitAck   IngestPublishWait = "ack"
	IngestPublishWaitFlush IngestPublishWait = "flush"
	IngestPublishWaitNone  IngestPublishWait = "none"
)

func (w IngestPublishWait) valid() bool {
	switch w {
	case IngestPublishWaitAck, IngestPublishWaitFlush, IngestPublishWaitNone:
		return true
	default:
		return false
	}
}

type natsEventBus struct {
	log        *slog.Logger
	nc         *nats.Conn
	js         nats.JetStreamContext
	streamName string

	signingSecret     string
	ingestPublishWait IngestPublishWait
	warnUnsigned      sync.Once

	notification       NotificationStream
	notificationActive bool
}

// Option adjusts a bus at construction. Existing callers pass none.
type Option func(*natsEventBus)

// WithSigningSecret makes Publish sign every envelope with bsig.
func WithSigningSecret(secret string) Option {
	return func(b *natsEventBus) { b.signingSecret = secret }
}

// WithIngestPublishWait sets the post-publish wait used by BeginPublishCore.
// Unknown values keep the safe "flush" default rather than silently going
// fire-and-forget.
func WithIngestPublishWait(wait IngestPublishWait) Option {
	return func(b *natsEventBus) {
		if wait.valid() {
			b.ingestPublishWait = wait
		}
	}
}

var invalidJetStreamNameChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
var repeatedUnderscores = regexp.MustCompile(`_+`)
var leadingOrTrailingUnderscores = regexp.MustCompile(`^_+|_+$`)

func sanitizeJetStreamName(streamName string) string {
	normalized := invalidJetStreamNameChars.ReplaceAllString(streamName, "_")
	normalized = repeatedUnderscores.ReplaceAllString(normalized, "_")
	normalized = leadingOrTrailingUnderscores.ReplaceAllString(normalized, "")
	if normalized == "" {
		return "truckmoov_events"
	}
	return normalized
}

// buildStreamConfig is factored out of New so its fields (retention, bounds,
// replication) can be unit tested without a live NATS connection.
//
// Replicas is left unset (NATS default: 1) on this high-rate stream; requesting
// R3 against a cluster that has not formed would fail stream creation, which
// is fatal at start-up for every Go service. Notifications get R3 on their own
// stream instead, where a failure is not fatal (see streams.go).
func buildStreamConfig(streamName string, subjects []string) *nats.StreamConfig {
	// Bounded retention so a high-rate stream can never fill the data PVC and
	// stall JetStream. Discard oldest once limits are hit.
	return &nats.StreamConfig{
		Name:              streamName,
		Subjects:          subjects,
		Storage:           nats.FileStorage,
		Retention:         nats.LimitsPolicy,
		Discard:           nats.DiscardOld,
		MaxAge:            7 * 24 * time.Hour,
		MaxBytes:          1 << 30, // 1 GiB
		MaxMsgsPerSubject: 100_000,
	}
}

// Credentials is the login a service presents to the event bus. The zero
// value connects anonymously, which only a bus without authorization accepts.
type Credentials struct {
	User     string
	Password string
}

func (c Credentials) options() []nats.Option {
	options := []nats.Option{nats.Name("truckmoov-eventbus")}
	if c.User != "" {
		options = append(options, nats.UserInfo(c.User, c.Password))
	}
	return options
}

// connectionEvents logs what happens to the connection after start-up, so a
// dropped link or a refused reconnect is visible instead of silent.
func connectionEvents(log *slog.Logger) []nats.Option {
	return []nats.Option{
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			log.Warn("nats_disconnected", "error", errString(err))
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			log.Info("nats_reconnected", "server", nc.ConnectedUrlRedacted())
		}),
		nats.ClosedHandler(func(nc *nats.Conn) {
			log.Error("nats_connection_closed", "error", errString(nc.LastError()))
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			log.Error("nats_async_error", "error", errString(err))
		}),
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// New connects to NATS JetStream and ensures the event stream exists with
// bounded retention. It fails loudly (returns an error) rather than silently
// dropping events through a no-op bus — callers should treat a nil error as a
// hard requirement and exit on failure.
func New(ctx context.Context, natsURL, streamName string, creds Credentials, log *slog.Logger, opts ...Option) (EventBus, error) {
	effectiveStreamName := sanitizeJetStreamName(streamName)
	if effectiveStreamName != streamName {
		log.Warn("nats_stream_name_sanitized", "configured_stream", streamName, "effective_stream", effectiveStreamName)
	}

	options := append(creds.options(), connectionEvents(log)...)
	options = append(options, nats.MaxReconnects(-1))
	nc, err := nats.Connect(natsURL, options...)
	if err != nil {
		return nil, fmt.Errorf("connect nats %q: %w", natsURL, err)
	}

	// PublishAsyncMaxPending bounds unacked async publishes. At 1k VU each
	// tracking pod queues ~80-95/s; 4096 fills in ~43s and then the hot path
	// blocks, which is the latency ramp seen in the 1k runs. The node has
	// memory headroom, so buffer a full 5m spike (65k ≈ 11 min at that rate).
	js, err := nc.JetStream(nats.PublishAsyncMaxPending(65536))
	if err != nil {
		_ = nc.Drain()
		return nil, fmt.Errorf("init jetstream: %w", err)
	}

	bus := &natsEventBus{log: log, nc: nc, js: js, streamName: effectiveStreamName, ingestPublishWait: IngestPublishWaitFlush}
	for _, opt := range opts {
		opt(bus)
	}

	mainSplit, err := ensureMainStream(js, effectiveStreamName)
	if err != nil {
		_ = nc.Drain()
		return nil, err
	}
	if bus.notification.Name != "" {
		bus.notificationActive = ensureNotificationStream(js, effectiveStreamName, mainSplit, bus.notification, log)
	}

	_ = ctx
	log.Info("nats_eventbus_ready", "url", natsURL, "stream", effectiveStreamName, "notification_stream_active", bus.notificationActive)
	return bus, nil
}

// sign never fails the publish: an event that cannot be canonicalised goes out
// unsigned and verified consumers refuse it.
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

func (b *natsEventBus) Publish(ctx context.Context, subject string, envelope EventEnvelope) error {
	ack, err := b.BeginPublish(ctx, subject, envelope)
	if err != nil {
		return err
	}
	return ack()
}

// BeginPublish sends the message and returns an ack wait. Callers that have
// other critical-path work (e.g. Redis snapshot) can overlap it with the
// JetStream PubAck, then still fail the request if ack() errors — vendors
// need that 503 to retry.
func (b *natsEventBus) BeginPublish(_ context.Context, subject string, envelope EventEnvelope) (func() error, error) {
	payload, err := json.Marshal(b.sign(subject, envelope))
	if err != nil {
		return nil, fmt.Errorf("marshal event: %w", err)
	}

	future, err := b.js.PublishAsync(subject, payload)
	if err != nil {
		return nil, fmt.Errorf("publish event: %w", err)
	}

	// Info-per-publish saturates CPU/IO under GPS flood (~1k RPS); keep on Debug.
	b.log.Debug("event_published", "subject", subject, "type", envelope.Type, "tenant_id", envelope.TenantID)

	return func() error {
		select {
		case <-future.Ok():
			return nil
		case err := <-future.Err():
			return fmt.Errorf("publish event: %w", err)
		}
	}, nil
}

// BeginPublishCore starts a JetStream PublishAsync for GPS ingest and returns
// the wait selected by WithIngestPublishWait. The event is persisted exactly as
// with BeginPublish; the difference is only how long the HTTP handler waits.
// Under 1k VU the flush/PubAck round trip is the remaining p98 cost, so the
// flood profile sets "none" and still gets a 503 when the client is
// disconnected or the async window is full.
func (b *natsEventBus) BeginPublishCore(_ context.Context, subject string, envelope EventEnvelope) (func() error, error) {
	payload, err := json.Marshal(b.sign(subject, envelope))
	if err != nil {
		return nil, fmt.Errorf("marshal event: %w", err)
	}
	if !b.nc.IsConnected() {
		return nil, fmt.Errorf("publish event: %w", nats.ErrConnectionClosed)
	}
	future, err := b.js.PublishAsync(subject, payload)
	if err != nil {
		return nil, fmt.Errorf("publish event: %w", err)
	}
	b.log.Debug("event_published", "subject", subject, "type", envelope.Type, "tenant_id", envelope.TenantID, "mode", "js_async", "wait", string(b.ingestPublishWait))
	return func() error {
		switch b.ingestPublishWait {
		case IngestPublishWaitNone:
			return nil
		case IngestPublishWaitAck:
			select {
			case <-future.Ok():
				return nil
			case err := <-future.Err():
				return fmt.Errorf("publish event: %w", err)
			}
		default:
			if err := b.nc.FlushTimeout(100 * time.Millisecond); err != nil {
				return fmt.Errorf("publish event: %w", err)
			}
			return nil
		}
	}, nil
}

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

// subscribeNotification reads the notification stream from its first message:
// it starts empty and a work queue only holds unsent work. The durable left on
// the main stream from before the split keeps draining its backlog, and is
// deleted once empty; each message lives in one stream only, so nothing is
// sent twice.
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
		var envelope EventEnvelope
		if unmarshalErr := json.Unmarshal(msg.Data, &envelope); unmarshalErr != nil {
			b.log.Warn("event_unmarshal_failed", "error", unmarshalErr.Error())
			_ = msg.Ack()
			return
		}

		envelope.Subject = msg.Subject
		if handleErr := handler(context.Background(), envelope); handleErr != nil {
			b.log.Warn("event_handler_failed", "error", handleErr.Error(), "subject", subject)
			retryOrTerminate(msg, b.log, subject, func(attempts uint64) error {
				return b.deadLetter(msg.Subject, envelope, attempts, handleErr)
			})
			return
		}
		_ = msg.Ack()
	}
}

// Ping reports the broker as reachable only when the connection is live and a
// PING/PONG round-trip to the server completes within the context deadline.
func (b *natsEventBus) Ping(ctx context.Context) error {
	if b.nc == nil || !b.nc.IsConnected() {
		return fmt.Errorf("nats not connected")
	}
	timeout := 3 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining
		}
	}
	return b.nc.FlushTimeout(timeout)
}

// Broadcaster delivers every message to every running instance and keeps
// nothing for one that was down: for dropping in-memory caches, not for work
// that must happen once.
type Broadcaster interface {
	SubscribeEveryInstance(subject string, handler Handler) (Subscription, error)
}

func (b *natsEventBus) SubscribeEveryInstance(subject string, handler Handler) (Subscription, error) {
	sub, err := b.nc.Subscribe(subject, func(msg *nats.Msg) {
		var envelope EventEnvelope
		if json.Unmarshal(msg.Data, &envelope) != nil {
			return
		}
		envelope.Subject = msg.Subject
		if handleErr := handler(context.Background(), envelope); handleErr != nil {
			b.log.Warn("event_handler_failed", "error", handleErr.Error(), "subject", subject)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("subscribe to %s: %w", subject, err)
	}
	return sub, nil
}

func (b *natsEventBus) Close() error {
	if b.nc == nil {
		return nil
	}
	return b.nc.Drain()
}
