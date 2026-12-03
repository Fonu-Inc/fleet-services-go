package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

const (
	deadLetterConsumer      = "dead-letters"
	deadLetterPurgeInterval = time.Hour
)

type deadLetterWiring struct {
	bus        eventbus.EventBus
	verified   func(eventbus.Handler) eventbus.Handler
	log        *slog.Logger
	repository *infrastructure.PostgresDeadLetterRepository
	claims     application.EventClaimStore
	clock      application.Clock
	ids        application.IDGenerator
}

// wireDeadLetters stores every event the bus gave up on, so staff can see and
// replay them past the stream's seven day retention. Its table is created by
// the startup step that runs under the migration lock; callers pass nil when
// that failed, which turns the staff routes off rather than failing the
// service.
func wireDeadLetters(ctx context.Context, wiring deadLetterWiring) *application.DeadLetters {
	deadLetters := application.NewDeadLetters(
		wiring.repository,
		wiring.bus,
		infrastructure.NewPlatformAlertPublisher(wiring.bus, wiring.clock, wiring.ids),
		wiring.claims,
		wiring.clock,
		wiring.log,
	)
	if _, err := wiring.bus.Subscribe(ctx, application.DeadLetterSubject, deadLetterConsumer, wiring.verified(deadLetters.Handle)); err != nil {
		wiring.log.Error("dead_letter_subscribe_failed", "error", err.Error())
	}
	go runDeadLetterPurge(ctx, deadLetters, wiring.log)
	return deadLetters
}

func runDeadLetterPurge(ctx context.Context, deadLetters *application.DeadLetters, log *slog.Logger) {
	ticker := time.NewTicker(deadLetterPurgeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := deadLetters.Purge(ctx); err != nil {
				log.Warn("dead_letter_purge_failed", "error", err.Error())
			}
		}
	}
}
