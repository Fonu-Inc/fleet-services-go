package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/internal/tracking/infrastructure"
	trackinghttp "github.com/truckmoov/services-go/internal/tracking/interfaces/http"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/clock"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
	"github.com/truckmoov/services-go/pkg/ids"
	"github.com/truckmoov/services-go/pkg/logger"
	"github.com/truckmoov/services-go/pkg/otel"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
	"github.com/truckmoov/services-go/pkg/valhalla"
)

const (
	identityWarmupTimeout = 30 * time.Second
	identityRefreshEvery  = 30 * time.Minute
	placeLookupTimeout    = 5 * time.Second
	placeSweepIdle        = 5 * time.Second
)

func fatal(log *slog.Logger, event string, err error) {
	log.Error(event, "error", err.Error())
	os.Exit(1)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load("TRACKING", "3004")
	log := logger.New("tracking")
	slog.SetDefault(log)
	log.Info("jwt_key_id", "key_id", cfg.JWTKeyID)
	if err := cfg.Validate(); err != nil {
		fatal(log, "config_invalid", err)
	}
	if cfg.UsingDefaultJWTSecret() {
		log.Warn("jwt_secret_default", "detail", "JWT_SECRET is unset or the default placeholder; set it before running in production")
	}
	serviceCaller := cfg.ServiceCaller()
	userTokens, err := cfg.UserTokenVerifier()
	if err != nil {
		fatal(log, "user_token_keys_invalid", err)
	}

	shutdownTelemetry, err := otel.Setup(ctx, "tracking", log)
	if err != nil {
		fatal(log, "otel_setup_failed", err)
	}
	defer func() {
		if err := shutdownTelemetry(context.Background()); err != nil {
			log.Warn("otel_shutdown_failed", "error", err.Error())
		}
	}()

	bus := connectBus(ctx, cfg, log)
	defer func() {
		if err := bus.Close(); err != nil {
			log.Warn("eventbus_close_failed", "error", err.Error())
		}
	}()

	redisClient := redisstore.NewStore(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB).WithTLS(cfg.RedisTLS)
	eventPublisher := infrastructure.NewEventPublisher(bus)
	clock := clock.System{}
	idGenerator := ids.Prefixed{}
	latestLocationStore := infrastructure.NewRedisLatestLocationRepository(redisClient, cfg.LatestTTLSeconds)
	historyStore := infrastructure.NewOrderedAsyncHistoryRepository(
		infrastructure.NewRedisLocationHistoryRepository(redisClient, cfg.HistoryTTLSeconds),
		log,
	)
	imeiResolver := infrastructure.NewRedisIMEIResolver(redisClient, cfg.IMEIIdentityTTLSeconds)
	simResolver := infrastructure.NewRedisSIMResolver(redisClient, cfg.SIMTTLSeconds)

	stores := openTimescale(ctx, cfg, clock, log)
	defer stores.close()

	gate, suspensionSync, gateMetrics := buildGate(cfg, serviceCaller, redisClient, imeiResolver, clock, log)
	identityMetrics := infrastructure.NewPrometheusIdentityMetrics(gateMetrics.Registry())
	identitySource := infrastructure.NewFleetIdentityClient(cfg.FleetServiceURL, serviceCaller)
	warmup := application.NewWarmup(clock, identityWarmupTimeout)
	identityResolver := application.NewReadThroughResolver(imeiResolver, identitySource, gate, clock, identityMetrics, log)
	identitySync := application.NewIdentitySync(identitySource, imeiResolver, gate, warmup, identityMetrics, log)

	quarantine := application.NewQuarantine(infrastructure.NewInMemoryQuarantineRepository(), clock).
		WithAlerter(infrastructure.NewQuarantineAlerter(bus, log)).WithLogger(log)
	go quarantine.Run(ctx)

	events := subscriber{bus: bus, cfg: cfg, log: log}
	consumeDeviceIdentity := application.NewConsumeDeviceIdentityUseCase(identityResolver.EventSide(), log).WithQuarantine(quarantine).WithIdentitySource(identitySource)
	events.durable(ctx, "tm.*.device.identity.changed", "tracking-device-identity", "device_identity_subscribe_failed", consumeDeviceIdentity.Handle)
	events.durable(ctx, "tm.*.sim.changed", "tracking-sim-changed", "sim_changed_subscribe_failed", application.NewConsumeSIMChangedUseCase(simResolver, log).Handle)

	if gate != nil {
		events.tenantSuspension(application.NewConsumeTenantSuspensionUseCase(gate))
		if err := suspensionSync.LoadInitial(ctx, 3, time.Second); err != nil {
			log.Error("suspension_initial_load_failed", "error", err.Error())
		}
		go suspensionSync.Run(ctx, time.Duration(max(cfg.TrackingGateReloadSeconds, 5))*time.Second)
	}
	go identitySync.Run(ctx, identityRefreshEvery)

	messageRate := application.NewMessageRate(clock.Now())
	ingestLocation := application.NewIngestLocationUseCase(
		eventPublisher,
		latestLocationStore,
		clock,
		idGenerator,
		cfg.DefaultTenant,
		historyStore,
		application.TelemetryConfig{MaxAccuracyM: cfg.MaxAccuracyM, MaxSpeedKPH: cfg.MaxSpeedKPH},
		identityResolver,
		nil,
	).WithGate(gate).WithMessageRate(messageRate).WithQuarantine(quarantine).WithWarmup(warmup).WithIdentityMetrics(identityMetrics)
	if cfg.RoadMatchEnabled {
		roadMatch := newRoadMatchService(cfg, historyStore, eventPublisher, clock, idGenerator, log).
			WithMetrics(infrastructure.NewPrometheusRoadMatchMetrics(gateMetrics.Registry()))
		ingestLocation.WithRoadMatching(roadMatch)
	}
	stores.onReady(func(ready telemetryStores) {
		if ready.places != nil {
			locator := infrastructure.NewValhallaPlaceLocator(valhalla.NewClient(cfg.ValhallaURL, &http.Client{Timeout: placeLookupTimeout}))
			go application.NewPlaceNameSweep(ready.places, locator, log).Run(ctx, placeSweepIdle)
		}
	})
	if strings.TrimSpace(cfg.AuthServiceURL) != "" {
		stores.onReady(func(ready telemetryStores) {
			if ready.usage != nil {
				go application.NewServersUsage(ready.usage, infrastructure.NewAuthUsageEventClient(cfg.AuthServiceURL, serviceCaller), clock, log).Run(ctx)
			}
		})
	}
	publishAlert := application.NewPublishAlertUseCase(eventPublisher, clock, idGenerator, cfg.DefaultTenant)

	trackingQuery := application.NewTrackingQueryUseCase(latestLocationStore, historyStore, cfg.DefaultTenant)

	openIngest := os.Getenv("ALLOW_UNAUTHENTICATED_INGEST") == "true"
	warnIfIngestUnguarded(cfg, openIngest, log)
	// Telemetry queries stay nil, answering 503 rather than an empty 200, until Timescale is wired in.
	handler := trackinghttp.NewHandler(ingestLocation, publishAlert, trackingQuery, nil, cfg.GPSAPIKey, userTokens, activitylog.NewPublisher(bus)).
		WithGate(gate).WithMessageRate(messageRate).WithQuarantine(quarantine).WithOpenIngest(openIngest && !cfg.IsProduction()).
		WithVehicleScope(infrastructure.NewFleetLiveScopeClient(cfg.FleetServiceURL, serviceCaller))
	stores.whenReady(ctx, telemetryConsumers{
		ingest:     ingestLocation,
		quarantine: quarantine,
		query:      trackingQuery,
		handler:    handler,
		deviceQuery: func(store application.TelemetryStore) *application.DeviceTelemetryQueryUseCase {
			return application.NewDeviceTelemetryQueryUseCase(store, clock, cfg.StatusTimeoutSeconds, simResolver)
		},
	}.wire(ctx))
	accessClient := identity.NewAccessClient(cfg.AuthServiceURL, serviceCaller)
	events.accessChanged(accessClient)

	server := newHTTPHandler(serverDeps{
		cfg:         cfg,
		log:         log,
		bus:         bus,
		redis:       redisClient,
		warmup:      warmup,
		gate:        gate,
		gateMetrics: gateMetrics,
		access:      accessClient,
		userTokens:  userTokens,
	}, handler)
	if err := httpx.Run(ctx, ":"+cfg.Port, server, log); err != nil {
		fatal(log, "service_stopped", err)
	}
}

func connectBus(ctx context.Context, cfg config.Config, log *slog.Logger) eventbus.EventBus {
	publishWait := eventbus.IngestPublishWait(strings.ToLower(strings.TrimSpace(os.Getenv("TRACKING_INGEST_PUBLISH_WAIT"))))
	if publishWait == "" {
		publishWait = eventbus.IngestPublishWaitFlush
	}
	bus, err := eventbus.New(ctx, cfg.NATSURL, cfg.NATSStream, eventbus.Credentials{User: cfg.NATSUser, Password: cfg.NATSPassword}, log,
		eventbus.WithSigningSecret(cfg.EventSigningSecret),
		eventbus.WithIngestPublishWait(publishWait),
	)
	if err != nil {
		fatal(log, "eventbus_init_failed", err)
	}
	log.Info("ingest_publish_wait", "mode", string(publishWait))
	return bus
}

func buildGate(
	cfg config.Config,
	caller *identity.Caller,
	redisClient *redisstore.Store,
	resolver application.IMEIResolver,
	clock application.Clock,
	log *slog.Logger,
) (*application.IngestGate, *application.SuspensionSync, *infrastructure.PrometheusGateMetrics) {
	metrics := infrastructure.NewPrometheusGateMetrics()
	if !cfg.TrackingGateEnabled {
		log.Warn("suspension_gate_disabled", "detail", "TRACKING_GATE_ENABLED=false; suspended customers are not blocked")
		return nil, nil, metrics
	}
	gate := application.NewIngestGate(infrastructure.NewRedisSuspendedSeenStore(redisClient), metrics, clock, log)
	source := infrastructure.NewSuspensionSnapshotClient(cfg.AuthServiceURL, cfg.FleetServiceURL, caller)
	index := infrastructure.NewRedisSuspendedIMEIIndex(redisClient)
	return gate, application.NewSuspensionSync(source, gate, resolver, index, log), metrics
}

func newRoadMatchService(
	cfg config.Config,
	history application.LocationHistoryRepository,
	publisher application.RoadMatchPublisher,
	clock application.Clock,
	ids application.IDGenerator,
	log *slog.Logger,
) *application.RoadMatchService {
	timeout := time.Duration(cfg.RoadMatchTimeoutSeconds) * time.Second
	client := valhalla.NewClient(cfg.ValhallaURL, &http.Client{Timeout: timeout})
	return application.NewRoadMatchService(history, infrastructure.NewValhallaRoadMatcher(client), publisher, clock, ids, application.RoadMatchConfig{
		MinSpeedKPH: cfg.RoadMatchMinSpeedKPH,
		TracePoints: cfg.RoadMatchTracePoints,
		MaxTraceAge: time.Duration(cfg.RoadMatchMaxTraceAgeSeconds) * time.Second,
		Timeout:     timeout,
		Concurrency: cfg.RoadMatchConcurrency,
	}, log)
}
