package main

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/truckmoov/services-go/pkg/config"
	dbpool "github.com/truckmoov/services-go/pkg/db"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/logger"
	"github.com/truckmoov/services-go/pkg/otel"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load("DISPATCH", "3005")
	log := logger.New("dispatch")
	slog.SetDefault(log)
	log.Info("jwt_key_id", "key_id", cfg.JWTKeyID)

	if err := cfg.Validate(); err != nil {
		fatal(log, "config_invalid", err)
	}
	if cfg.UsingDefaultJWTSecret() {
		log.Warn("jwt_secret_default", "detail", "JWT_SECRET is unset or the default placeholder; set it before running in production")
	}
	userTokens, err := cfg.UserTokenVerifier()
	if err != nil {
		fatal(log, "user_token_keys_invalid", err)
	}

	shutdownTelemetry, err := otel.Setup(ctx, "dispatch", log)
	if err != nil {
		fatal(log, "otel_setup_failed", err)
	}
	defer func() { _ = shutdownTelemetry(context.Background()) }()

	bus, err := eventbus.New(ctx, cfg.NATSURL, cfg.NATSStream, eventbus.Credentials{User: cfg.NATSUser, Password: cfg.NATSPassword}, log, eventbus.WithSigningSecret(cfg.EventSigningSecret))
	if err != nil {
		fatal(log, "eventbus_init_failed", err)
	}
	defer func() { _ = bus.Close() }()

	db, err := sql.Open("pgx", cfg.PostgresDSN())
	if err != nil {
		fatal(log, "postgres_open_failed", err)
	}
	defer func() { _ = db.Close() }()
	dbpool.ConfigurePool(db)
	if err := db.PingContext(ctx); err != nil {
		fatal(log, "postgres_ping_failed", err)
	}

	repos := newRepositories(db)
	if err := prepareSchema(ctx, cfg, db, repos, log); err != nil {
		os.Exit(1)
	}

	solver, err := dialRouteSolver(cfg, log)
	if err != nil {
		fatal(log, "route_solver_dial_failed", err, "address", cfg.RouteSolverAddr)
	}
	if solver != nil {
		defer func() { _ = solver.Close() }()
	}

	handler := buildHandler(ctx, cfg, bus, db, repos, solver, log)
	server := buildHTTPStack(cfg, bus, db, handler, userTokens, log)
	if err := httpx.Run(ctx, ":"+cfg.Port, server, log); err != nil {
		fatal(log, "service_stopped", err)
	}
}

func fatal(log *slog.Logger, event string, err error, attrs ...any) {
	log.Error(event, append([]any{"error", err.Error()}, attrs...)...)
	os.Exit(1)
}
