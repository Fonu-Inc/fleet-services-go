package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	solverv1 "github.com/truckmoov/services-go/api/proto/gen/proto/solver/v1"
	"github.com/truckmoov/services-go/internal/dispatch/application"
	"github.com/truckmoov/services-go/internal/dispatch/infrastructure"
	dispatchhttp "github.com/truckmoov/services-go/internal/dispatch/interfaces/http"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/alert"
	"github.com/truckmoov/services-go/pkg/clock"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
	"github.com/truckmoov/services-go/pkg/ids"
)

type repositories struct {
	jobs          *infrastructure.PostgresJobRepository
	offers        *infrastructure.PostgresJobOfferRepository
	relationships *infrastructure.PostgresAggregatorRelationshipRepository
	ratings       *infrastructure.PostgresOperatorRatingRepository
	settlements   *infrastructure.PostgresSettlementRepository
	activity      *infrastructure.PostgresAggregatorActivityRepository
}

func newRepositories(db *sql.DB) repositories {
	return repositories{
		jobs:          infrastructure.NewPostgresJobRepository(db),
		offers:        infrastructure.NewPostgresJobOfferRepository(db),
		relationships: infrastructure.NewPostgresAggregatorRelationshipRepository(db),
		ratings:       infrastructure.NewPostgresOperatorRatingRepository(db),
		settlements:   infrastructure.NewPostgresSettlementRepository(db),
		activity:      infrastructure.NewPostgresAggregatorActivityRepository(db),
	}
}

func prepareSchema(ctx context.Context, cfg config.Config, db *sql.DB, repos repositories, log *slog.Logger) error {
	// The first EnsureSchema is fatal; the rest only log, as they always have.
	ensureSchema := func(ctx context.Context) error {
		if err := repos.jobs.EnsureSchema(ctx); err != nil {
			log.Error("dispatch_schema_init_failed", "error", err.Error())
			return err
		}
		bestEffort := []struct {
			event  string
			schema func(context.Context) error
		}{
			{"job_offer_schema_failed", repos.offers.EnsureSchema},
			{"aggregator_relationship_schema_failed", repos.relationships.EnsureSchema},
			{"operator_rating_schema_failed", repos.ratings.EnsureSchema},
			{"settlement_schema_failed", repos.settlements.EnsureSchema},
			{"aggregator_activity_schema_failed", repos.activity.EnsureSchema},
		}
		for _, step := range bestEffort {
			if err := step.schema(ctx); err != nil {
				log.Error(step.event, "error", err)
			}
		}
		return nil
	}

	if !cfg.MigrateOnStart {
		log.Warn("migrations_disabled", "setting", "DB_MIGRATE_ON_START", "race_protection", "off")
		return ensureSchema(ctx)
	}
	// Migrations and EnsureSchema share one advisory lock so two replicas cannot run DDL at once.
	err := migrate.UpWithCallback(ctx, db, "dispatch", migrations.Dispatch(), migrate.Options{
		LockID:      migrate.LockIDSharedPostgres,
		LockTimeout: cfg.MigrateLockTimeout,
		Logger:      log,
	}, ensureSchema)
	if err != nil {
		log.Error("dispatch_migrations_failed", "error", err.Error())
	}
	return err
}

// dialRouteSolver returns nil when no solver is configured; route optimisation then plans straight lines.
func dialRouteSolver(cfg config.Config, log *slog.Logger) (*grpc.ClientConn, error) {
	if cfg.RouteSolverAddr == "" {
		log.Warn("route_solver_disabled", "detail", "ROUTE_SOLVER_ADDR is empty; route optimization falls back to a straight-line planner with no turn-by-turn geometry or alternate routes")
		return nil, nil
	}
	conn, err := grpc.NewClient(cfg.RouteSolverAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	log.Info("route_solver_enabled", "address", cfg.RouteSolverAddr, "valhalla_url", cfg.ValhallaURL)
	return conn, nil
}

func buildHandler(ctx context.Context, cfg config.Config, bus eventbus.EventBus, db *sql.DB, repos repositories, solver *grpc.ClientConn, log *slog.Logger) *dispatchhttp.Handler {
	clk := clock.System{}
	idGen := ids.Fixed("evt")
	serviceCaller := cfg.ServiceCaller()
	valhalla := infrastructure.NewValhallaClient(cfg.ValhallaURL)
	fleetClient := infrastructure.NewFleetClient(cfg.FleetServiceURL, serviceCaller, nil)

	publishJobStatus := application.NewPublishJobStatusChangedUseCase(infrastructure.NewJobStatusEventPublisher(bus), clk, idGen, cfg.DefaultTenant)
	jobLifecycle := application.NewJobLifecycleUseCase(repos.jobs, publishJobStatus, infrastructure.NewDriverInstructionNotifier(bus), clk, idGen, cfg.DefaultTenant).
		WithFleetDirectory(fleetClient)

	var routeOptimizer application.RouteOptimizer
	if solver != nil {
		routeOptimizer = infrastructure.NewSolverRouteOptimizer(solverv1.NewRouteSolverClient(solver), valhalla, cfg.RouteSolverAuthToken)
	}

	// The map only needs geometry, so it calls Valhalla directly rather than the solver.
	var routeShaper application.RouteShaper
	var roadRouter application.RoadRouter
	if cfg.ValhallaURL != "" {
		shaper := infrastructure.NewValhallaRouteShaper(valhalla)
		routeShaper, roadRouter = shaper, shaper
		jobLifecycle = jobLifecycle.WithRouteEstimator(shaper)
	} else {
		log.Warn("active_jobs_map_geometry_disabled", "detail", "VALHALLA_URL is empty; the overview map returns stops without route lines")
	}

	etaMonitor := application.NewEtaMonitorUseCase(repos.jobs, repos.jobs, infrastructure.NewAlertEventPublisher(bus), clk)
	go every(ctx, time.Minute, func() { etaMonitor.Check(ctx) })

	handler := dispatchhttp.NewHandler(
		publishJobStatus,
		jobLifecycle,
		application.NewRoutingUseCase(repos.jobs, clk, cfg.DefaultTenant, routeOptimizer),
		application.NewSendJobInstructionUseCase(repos.jobs, infrastructure.NewNotificationJobInstructionSender(cfg.NotificationServiceURL, serviceCaller, nil), clk, idGen, cfg.DefaultTenant),
		activitylog.NewPublisher(bus),
		fleetClient,
	).
		WithActiveJobsMap(application.NewActiveJobsMapUseCase(repos.jobs, clk, cfg.DefaultTenant, time.Duration(cfg.ActiveJobsMapCacheSeconds)*time.Second, routeShaper)).
		WithDriverTripSecret(cfg.JWTSecret).
		WithJobAttachments(application.NewJobAttachmentUseCase(repos.jobs, infrastructure.NewPostgresJobAttachmentStore(db), clk, idGen))
	if roadRouter != nil {
		handler = handler.WithRoadRouter(roadRouter)
	}

	createOffer := wireJobOffers(ctx, handler, cfg, bus, repos, log)
	wireAggregator(ctx, handler, cfg, repos, createOffer, log)
	return handler
}

func wireJobOffers(ctx context.Context, handler *dispatchhttp.Handler, cfg config.Config, bus eventbus.EventBus, repos repositories, log *slog.Logger) *application.CreateJobOfferUseCase {
	clk := clock.System{}
	entitlements := infrastructure.NewAuthEntitlementsReader(cfg.AuthServiceURL, cfg.ServiceCaller(), nil)
	publisher := infrastructure.NewJobOfferEventPublisher(bus)
	activeJobs := repos.jobs.CountActive

	createOffer := application.NewCreateJobOfferUseCase(repos.offers, repos.jobs, repos.relationships, publisher, clk, ids.Fixed("evt"))
	handler.WithJobOffers(
		createOffer,
		application.NewAcceptJobOfferUseCase(repos.offers, entitlements, activeJobs, publisher, clk),
		application.NewDeclineJobOfferUseCase(repos.offers, publisher, clk),
		application.NewListJobOffersUseCase(repos.offers),
		application.NewActiveJobCapacityUseCase(entitlements, activeJobs),
	)

	expireOffers := application.NewExpireJobOffersUseCase(repos.offers, clk)
	go every(ctx, time.Minute, func() {
		if expired, err := expireOffers.Execute(ctx); err != nil {
			log.Error("job_offer_expiry_failed", "error", err)
		} else if expired > 0 {
			log.Warn("job_offers_expired", "count", expired)
		}
	})
	return createOffer
}

func wireAggregator(ctx context.Context, handler *dispatchhttp.Handler, cfg config.Config, repos repositories, createOffer *application.CreateJobOfferUseCase, log *slog.Logger) {
	clk := clock.System{}
	idGen := ids.Fixed("evt")
	serviceCaller := cfg.ServiceCaller()
	fleetCounts := infrastructure.NewFleetCountsReader(cfg.FleetServiceURL, serviceCaller, nil)
	compliance := infrastructure.NewComplianceStatusReader(cfg.FleetServiceURL, serviceCaller, nil)

	handler.WithAggregator(
		application.NewSummaryFiguresUseCase(repos.relationships, repos.jobs, fleetCounts, repos.ratings),
		application.NewListLinkedOperatorsUseCase(repos.relationships, repos.jobs, fleetCounts, repos.ratings),
		application.NewAddOperatorUseCase(repos.relationships, clk, idGen),
		application.NewRemoveOperatorUseCase(repos.relationships, repos.offers, repos.jobs, clk),
		application.NewAcceptAggregatorInviteUseCase(repos.relationships, repos.activity, clk, idGen),
		application.NewSubDispatchQueueUseCase(repos.offers, repos.jobs),
		application.NewAssignSubDispatchJobUseCase(repos.relationships, createOffer, repos.activity, clk, idGen),
		application.NewOperatorPerformanceUseCase(repos.relationships, repos.offers, repos.jobs, repos.ratings, clk),
		application.NewTopPerformingOperatorsUseCase(repos.relationships, repos.offers, repos.jobs, repos.ratings),
		application.NewRateOperatorUseCase(repos.relationships, repos.offers, repos.jobs, repos.ratings, clk, idGen),
		application.NewListSettlementsUseCase(repos.settlements),
		application.NewPaySettlementUseCase(repos.settlements, repos.activity, clk, idGen),
		application.NewListAggregatorActivityUseCase(repos.activity),
		application.NewComplianceSnapshotUseCase(repos.relationships, compliance),
	)

	closeWeek := application.NewWeeklySettlementCloseUseCase(repos.relationships, repos.offers, repos.jobs, repos.settlements, clk, idGen)
	closeSettlements := func() {
		if closed, err := closeWeek.Execute(ctx); err != nil {
			log.Error("settlement_close_failed", "error", err)
		} else if closed > 0 {
			log.Info("settlements_closed", "count", closed)
		}
	}
	// At start and hourly, so a restart never delays the close; closing twice is a no-op.
	go func() {
		closeSettlements()
		every(ctx, time.Hour, closeSettlements)
	}()
}

func every(ctx context.Context, interval time.Duration, run func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			run()
		case <-ctx.Done():
			return
		}
	}
}

func buildHTTPStack(cfg config.Config, bus eventbus.EventBus, db *sql.DB, handler *dispatchhttp.Handler, userTokens *identity.UserTokenVerifier, log *slog.Logger) http.Handler {
	accessClient := identity.NewAccessClient(cfg.AuthServiceURL, cfg.ServiceCaller())
	if broadcaster, ok := bus.(eventbus.Broadcaster); ok {
		if _, err := broadcaster.SubscribeEveryInstance(identity.AccessChangedSubject, func(_ context.Context, e eventbus.EventEnvelope) error {
			accessClient.Changed(e.Data)
			return nil
		}); err != nil {
			log.Warn("access_changed_subscribe_failed", "error", err.Error())
		}
	}

	mux := http.NewServeMux()
	routes := httpx.NewRoutes(mux, cfg.PortalEnforced, log, httpx.RefusalPublisher(bus, "dispatch")).EnforcePermissions(cfg.PermissionsEnforced)
	handler.RegisterRoutes(routes)

	metrics := httpx.NewMetrics(cfg.ServiceName)
	public := []httpx.Audience{httpx.Public}
	routes.Handle("/metrics", public, httpx.None(), metrics.Handler())
	readiness := httpx.ReadinessHandler("dispatch",
		httpx.ReadinessCheck{Name: "postgres", Probe: db.PingContext},
		httpx.ReadinessCheck{Name: "nats", Probe: bus.Ping},
	)
	routes.Handle("/ready", public, httpx.None(), readiness)
	routes.Handle("/dispatch/ready", public, httpx.None(), readiness)

	server := metrics.Middleware(mux)
	// Kong answers CORS when deployed; SERVICE_CORS_ENABLED is for local runs without Kong.
	if cfg.CORSEnabled {
		server = httpx.WithCORS(server, cfg.CORSOrigins)
	}
	server = httpx.WithRateLimit(server, cfg.RateLimitRPS, cfg.RateLimitBurst)
	server = httpx.WithCurrentAccess(server, accessClient)
	server = httpx.WithServiceCallers(server, cfg.ServiceTokenVerifier(), httpx.ServiceRoles{
		"fleet":        "DISPATCHER",
		"notification": "DISPATCHER",
	})
	server = httpx.WithAuthContext(server, userTokens)
	server = httpx.WithErrorAlerts(server, alert.NewNtfyClient(cfg.NtfyErrorTopicURL, cfg.NtfyErrorAuthToken), httpx.NewRecentRequests(3), cfg.ServiceName)
	return httpx.WithLogging(server, log)
}
