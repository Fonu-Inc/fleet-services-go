package cornering

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

const LocationSubject = "tm.*.vehicle.location.updated"

type ConsumerConfig struct {
	Stream    string
	Durable   string
	BatchSize int
	Decoders  int
}

// DurableName is one consumer per partition: each sees every location event and keeps its own vehicles.
func DurableName(partition int) string {
	return fmt.Sprintf("tracking-cornering-p%d", partition)
}

// Consume pulls location events in batches until ctx ends. The consumer never acks: a missed fix
// costs at most one turn, and acking every fix would double the broker's work for nothing.
func Consume(ctx context.Context, js nats.JetStreamContext, cfg ConsumerConfig, w *Worker, log *slog.Logger) error {
	sub, err := js.PullSubscribe(LocationSubject, cfg.Durable,
		nats.BindStream(cfg.Stream),
		nats.AckNone(),
		nats.DeliverNew(),
		nats.MaxRequestBatch(cfg.BatchSize),
		// A partition dropped by a rescale is cleaned up instead of lingering.
		nats.InactiveThreshold(time.Hour),
	)
	if err != nil {
		return fmt.Errorf("pull subscribe %s: %w", cfg.Durable, err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	log.Info("cornering_consumer_ready", "durable", cfg.Durable, "batch", cfg.BatchSize, "decoders", cfg.Decoders)

	msgs := make(chan *nats.Msg, cfg.BatchSize*2)
	var decoders sync.WaitGroup
	for range max(cfg.Decoders, 1) {
		decoders.Add(1)
		go func() {
			defer decoders.Done()
			for m := range msgs {
				w.Ingest(ctx, m.Subject, m.Data)
			}
		}()
	}
	defer func() {
		close(msgs)
		decoders.Wait()
	}()

	for ctx.Err() == nil {
		batch, err := sub.Fetch(cfg.BatchSize, nats.MaxWait(2*time.Second))
		if err != nil && !errors.Is(err, nats.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				return nil
			}
			log.Warn("cornering_fetch_failed", "error", err.Error())
			select {
			case <-time.After(time.Second):
			case <-ctx.Done():
			}
			continue
		}
		for _, m := range batch {
			select {
			case msgs <- m:
			case <-ctx.Done():
				return nil
			}
		}
	}
	return nil
}
