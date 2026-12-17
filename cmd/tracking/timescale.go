package main

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/internal/tracking/infrastructure"
	"github.com/truckmoov/services-go/pkg/config"
	dbpool "github.com/truckmoov/services-go/pkg/db"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
)

type telemetryStores struct {
	telemetry  application.TelemetryStore
	tripStats  *application.TripStatsUseCase
	trace      *application.VehicleTraceUseCase
	tracks     application.VehicleTracksReader
	quarantine application.QuarantineStore
	places     application.PlaceNameStore
	close      func()
}

// openTimescale is best-effort: without it the live path (Redis + NATS) still
// works and telemetry history stays off until it recovers.
func openTimescale(ctx context.Context, cfg config.Config, clock application.Clock, log *slog.Logger) telemetryStores {
	stores := telemetryStores{quarantine: infrastructure.NewInMemoryQuarantineRepository(), close: func() {}}
	db, err := sql.Open("pgx", cfg.TimescaleDSN())
	if err != nil {
		log.Warn("timescale_open_failed", "error", err.Error())
		return stores
	}
	stores.close = func() {
		if err := db.Close(); err != nil {
			log.Warn("timescale_close_failed", "error", err.Error())
		}
	}
	dbpool.ConfigurePool(db)
	if err := db.PingContext(ctx); err != nil {
		log.Warn("timescale_ping_failed", "error", err.Error())
		return stores
	}

	repo := infrastructure.NewTimescaleTelemetryRepository(db, log, cfg.TelemetryRetentionDays)
	quarantineRepo := infrastructure.NewPostgresQuarantineRepository(db)
	placeRepo := infrastructure.NewPostgresPlaceNameRepository(db)
	repoReady, placesReady := false, false
	ensureSchema := func(ctx context.Context) {
		if err := repo.EnsureSchema(ctx); err != nil {
			log.Warn("timescale_schema_failed", "error", err.Error())
		} else {
			repoReady = true
		}
		if err := quarantineRepo.EnsureSchema(ctx); err != nil {
			log.Warn("quarantine_schema_failed", "error", err.Error(), "detail", "unknown devices are listed from memory only")
		} else {
			stores.quarantine = quarantineRepo
		}
		if err := placeRepo.EnsureSchema(ctx); err != nil {
			log.Warn("place_names_schema_failed", "error", err.Error(), "detail", "trip ends show coordinates only")
		} else {
			placesReady = true
		}
	}

	if cfg.MigrateOnStart {
		// EnsureSchema runs under the migration advisory lock so two replicas cannot apply it at once.
		err := migrate.UpWithCallback(ctx, db, "tracking", migrations.Tracking(), migrate.Options{
			LockID:      migrate.LockIDTimescale,
			LockTimeout: cfg.MigrateLockTimeout,
			Logger:      log,
		}, func(ctx context.Context) error {
			ensureSchema(ctx)
			return nil
		})
		if err != nil {
			log.Error("tracking_migrations_failed", "error", err.Error())
			if !repoReady {
				ensureSchema(ctx)
			}
		}
	} else {
		log.Warn("migrations_disabled", "setting", "DB_MIGRATE_ON_START", "race_protection", "off")
		ensureSchema(ctx)
	}

	if repoReady {
		stores.telemetry = infrastructure.NewAsyncTelemetryStore(repo, cfg.TelemetryAsyncInflight, log)
		stores.tripStats = application.NewTripStatsUseCase(repo, clock)
		stores.trace = application.NewVehicleTraceUseCase(repo, repo).WithPlayback(repo)
		if placesReady {
			stores.places = placeRepo
			stores.trace.WithPlaceNames(placeRepo, log)
		}
		stores.tracks = repo
		log.Info("telemetry_store_ready")
	}
	return stores
}
