package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/internal/tracking/infrastructure"
	trackinghttp "github.com/truckmoov/services-go/internal/tracking/interfaces/http"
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
	usage      application.TelemetryUsageReader
}

const (
	timescaleRetryMin = 2 * time.Second
	timescaleRetryMax = 30 * time.Second
)

// timescale is best-effort: without it the live path (Redis + NATS) still works,
// and whenReady keeps retrying in the background so telemetry history heals without a restart.
type timescale struct {
	telemetryStores // the first attempt's stores, zero when it failed
	err             error
	connect         func(context.Context) (telemetryStores, error)
	log             *slog.Logger
	minWait         time.Duration
	maxWait         time.Duration
	hooks           []func(telemetryStores)

	mu      sync.Mutex
	stopped bool
	closeDB func()
}

func openTimescale(ctx context.Context, cfg config.Config, clock application.Clock, log *slog.Logger) *timescale {
	t := &timescale{
		connect: func(ctx context.Context) (telemetryStores, error) {
			return connectTimescale(ctx, cfg, clock, log)
		},
		log:     log,
		minWait: timescaleRetryMin,
		maxWait: timescaleRetryMax,
	}
	t.start(ctx)
	return t
}

func (t *timescale) start(ctx context.Context) {
	t.telemetryStores, t.err = t.connect(ctx)
	t.closeDB = t.telemetryStores.close
	if t.err != nil {
		t.log.Warn("timescale_unavailable", "error", t.err.Error(), "attempt", 1, "detail", "telemetry history is off; retrying in the background")
	}
}

// onReady queues fn to run with the stores once Timescale is reachable. Call it before whenReady.
func (t *timescale) onReady(fn func(telemetryStores)) {
	t.hooks = append(t.hooks, fn)
}

// whenReady wires the stores now when the first attempt worked, otherwise once a background retry gets through.
func (t *timescale) whenReady(ctx context.Context, wire func(telemetryStores)) {
	hooks := append([]func(telemetryStores){wire}, t.hooks...)
	ready := func(stores telemetryStores) {
		for _, fn := range hooks {
			fn(stores)
		}
	}
	if t.err == nil {
		ready(t.telemetryStores)
		return
	}
	go t.retry(ctx, ready)
}

func (t *timescale) retry(ctx context.Context, wire func(telemetryStores)) {
	wait, attempt, lastStage := t.minWait, 1, stageOf(t.err)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		attempt++
		stores, err := t.connect(ctx)
		if err == nil {
			if t.adopt(stores) {
				wire(stores)
				t.log.Info("timescale_recovered", "attempts", attempt)
			}
			return
		}
		if stage := stageOf(err); stage != lastStage {
			t.log.Warn("timescale_unavailable", "error", err.Error(), "attempt", attempt)
			lastStage = stage
		}
		wait = min(wait*2, t.maxWait)
		timer.Reset(wait)
	}
}

func (t *timescale) adopt(stores telemetryStores) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		stores.close()
		return false
	}
	t.closeDB = stores.close
	return true
}

// close shadows the embedded stores' close so a database opened by the retry is closed too.
func (t *timescale) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	t.closeDB()
}

// telemetryConsumers is everything that reads or writes Timescale; wire hands it the stores once they are ready.
type telemetryConsumers struct {
	ingest      *application.IngestLocationUseCase
	quarantine  *application.Quarantine
	query       *application.TrackingQueryUseCase
	handler     *trackinghttp.Handler
	deviceQuery func(application.TelemetryStore) *application.DeviceTelemetryQueryUseCase
}

func (c telemetryConsumers) wire(ctx context.Context) func(telemetryStores) {
	return func(ready telemetryStores) {
		c.ingest.UseTelemetryStore(ready.telemetry)
		c.query.UseRecordedTracks(ready.tracks)
		if ready.quarantine != nil {
			c.quarantine.UseStore(ctx, ready.quarantine)
		}
		c.handler.WithTripStats(ready.tripStats).WithVehicleTrace(ready.trace).WithDeviceTelemetryQuery(c.deviceQuery(ready.telemetry))
	}
}

type stageError struct {
	stage string
	err   error
}

func (e stageError) Error() string { return e.stage + ": " + e.err.Error() }
func (e stageError) Unwrap() error { return e.err }

func stageOf(err error) string {
	var se stageError
	if errors.As(err, &se) {
		return se.stage
	}
	return ""
}

func connectTimescale(ctx context.Context, cfg config.Config, clock application.Clock, log *slog.Logger) (telemetryStores, error) {
	stores := telemetryStores{close: func() {}}
	db, err := sql.Open("pgx", cfg.TimescaleDSN())
	if err != nil {
		return stores, stageError{"open", err}
	}
	stores.close = func() {
		if err := db.Close(); err != nil {
			log.Warn("timescale_close_failed", "error", err.Error())
		}
	}
	dbpool.ConfigurePool(db)
	if err := db.PingContext(ctx); err != nil {
		stores.close()
		return telemetryStores{close: func() {}}, stageError{"ping", err}
	}
	var schemaErr, quarantineErr, placesErr, migrateErr error

	repo := infrastructure.NewTimescaleTelemetryRepository(db, log, cfg.TelemetryRetentionDays)
	quarantineRepo := infrastructure.NewPostgresQuarantineRepository(db)
	placeRepo := infrastructure.NewPostgresPlaceNameRepository(db)
	repoReady, placesReady := false, false
	ensureSchema := func(ctx context.Context) {
		if err := repo.EnsureSchema(ctx); err != nil {
			schemaErr = err
		} else {
			repoReady = true
		}
		if err := quarantineRepo.EnsureSchema(ctx); err != nil {
			quarantineErr = err
		} else {
			stores.quarantine = quarantineRepo
		}
		if err := placeRepo.EnsureSchema(ctx); err != nil {
			placesErr = err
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
			migrateErr = err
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
		stores.usage = repo
		log.Info("telemetry_store_ready")
	}
	if !repoReady {
		stores.close()
		if schemaErr == nil {
			schemaErr = migrateErr
		}
		return telemetryStores{close: func() {}}, stageError{"schema", schemaErr}
	}
	if migrateErr != nil {
		log.Error("tracking_migrations_failed", "error", migrateErr.Error())
	}
	if quarantineErr != nil {
		log.Warn("quarantine_schema_failed", "error", quarantineErr.Error(), "detail", "unknown devices are listed from memory only")
	}
	if placesErr != nil {
		log.Warn("place_names_schema_failed", "error", placesErr.Error(), "detail", "trip ends show coordinates only")
	}
	return stores, nil
}
