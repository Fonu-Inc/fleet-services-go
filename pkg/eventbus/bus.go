package eventbus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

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

type Option func(*natsEventBus)

func WithSigningSecret(secret string) Option {
	return func(b *natsEventBus) { b.signingSecret = secret }
}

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

func New(_ context.Context, natsURL, streamName string, creds Credentials, log *slog.Logger, opts ...Option) (EventBus, error) {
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

	// Sized to buffer a five-minute GPS spike instead of blocking the ingest path.
	js, err := nc.JetStream(nats.PublishAsyncMaxPending(65536))
	if err != nil {
		return nil, closeOnError(nc, fmt.Errorf("init jetstream: %w", err))
	}

	bus := &natsEventBus{log: log, nc: nc, js: js, streamName: effectiveStreamName, ingestPublishWait: IngestPublishWaitFlush}
	for _, opt := range opts {
		opt(bus)
	}

	mainSplit, err := ensureMainStream(js, effectiveStreamName)
	if err != nil {
		return nil, closeOnError(nc, err)
	}
	if bus.notification.Name != "" {
		bus.notificationActive = ensureNotificationStream(js, effectiveStreamName, mainSplit, bus.notification, log)
	}

	log.Info("nats_eventbus_ready", "url", natsURL, "stream", effectiveStreamName, "notification_stream_active", bus.notificationActive)
	return bus, nil
}

func closeOnError(nc *nats.Conn, err error) error {
	if drainErr := nc.Drain(); drainErr != nil {
		return errors.Join(err, fmt.Errorf("drain nats: %w", drainErr))
	}
	return err
}

// JetStreamer hands a worker the stream for pull consumers, which Subscribe does not offer.
type JetStreamer interface {
	JetStream() nats.JetStreamContext
}

func (b *natsEventBus) JetStream() nats.JetStreamContext { return b.js }

func (b *natsEventBus) Ping(ctx context.Context) error {
	if b.nc == nil || !b.nc.IsConnected() {
		return errors.New("nats not connected")
	}
	timeout := 3 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining
		}
	}
	return b.nc.FlushTimeout(timeout)
}

func (b *natsEventBus) Close() error {
	if b.nc == nil {
		return nil
	}
	return b.nc.Drain()
}
