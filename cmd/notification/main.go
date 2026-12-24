package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/clock"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/ids"
	"github.com/truckmoov/services-go/pkg/logger"
	"github.com/truckmoov/services-go/pkg/otel"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
)

var errCipherRequired = errors.New("whatsapp account cipher is required in production")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	cfg := config.Load("NOTIFICATION", "3003")
	log := logger.New("notification")
	slog.SetDefault(log)
	err := run(ctx, cfg, log)
	stop()
	if err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	log.Info("jwt_key_id", "key_id", cfg.JWTKeyID)
	if err := cfg.Validate(); err != nil {
		log.Error("config_invalid", "error", err.Error())
		return err
	}
	if cfg.UsingDefaultJWTSecret() {
		log.Warn("jwt_secret_default", "detail", "JWT_SECRET is unset or the default placeholder; set it before running in production")
	}
	userTokens, err := cfg.UserTokenVerifier()
	if err != nil {
		log.Error("user_token_keys_invalid", "error", err.Error())
		return err
	}

	shutdownTelemetry, err := otel.Setup(ctx, "notification", log)
	if err != nil {
		log.Error("otel_setup_failed", "error", err.Error())
		return err
	}
	defer func() { _ = shutdownTelemetry(context.Background()) }()

	db, err := openPostgres(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	repos := newRepositories(db)
	if err := prepareSchema(ctx, cfg, db, repos, log); err != nil {
		return err
	}

	bus, err := eventbus.New(ctx, cfg.NATSURL, cfg.NATSStream, eventbus.Credentials{User: cfg.NATSUser, Password: cfg.NATSPassword}, log,
		eventbus.WithSigningSecret(cfg.EventSigningSecret),
		eventbus.WithNotificationStream(eventbus.NotificationStream{
			Name:     cfg.NATSNotificationStream,
			Replicas: cfg.NATSNotificationStreamReplicas,
			MaxBytes: int64(cfg.NATSNotificationStreamMaxBytes),
		}),
	)
	if err != nil {
		log.Error("eventbus_init_failed", "error", err.Error())
		return err
	}
	defer func() { _ = bus.Close() }()

	redisClient := redisstore.NewStore(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB).WithTLS(cfg.RedisTLS)
	providers, err := newProviders(cfg, log, repos, redisClient)
	if err != nil {
		return err
	}

	w := &wiring{
		cfg:        cfg,
		log:        log,
		bus:        bus,
		redis:      redisClient,
		repos:      repos,
		providers:  providers,
		caller:     cfg.ServiceCaller(),
		clock:      clock.System{},
		ids:        ids.Prefixed{},
		outbox:     infrastructure.NewRedisOutboxRepository(redisClient),
		activity:   activitylog.NewPublisher(bus),
		deliveries: infrastructure.NewDeliveryEventPublisher(bus),
		claims:     infrastructure.NewRedisEventClaims(redisClient),
	}
	w.charger = infrastructure.NewAuthUsageCharger(cfg.AuthServiceURL, w.caller, nil)
	w.usage = infrastructure.NewMessageUsageEventPublisher(bus, w.ids)
	providers.sms.WithUsagePublisher(w.usage)
	providers.whatsApp.WithUsagePublisher(w.usage)
	providers.email.WithUsagePublisher(w.usage)
	w.verified = func(handler eventbus.Handler) eventbus.Handler {
		return eventbus.Verified(handler, cfg.EventSigningSecret, eventbus.VerifyOptions{AcceptUnsigned: cfg.EventAcceptUnsigned}, log)
	}

	handler := w.build(ctx)
	server := w.httpHandler(handler, db, userTokens)
	if err := httpx.Run(ctx, ":"+cfg.Port, httpx.WithLogging(server, log), log); err != nil {
		log.Error("service_stopped", "error", err.Error())
		return err
	}
	return nil
}
