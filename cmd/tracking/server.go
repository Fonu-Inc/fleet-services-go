package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/internal/tracking/infrastructure"
	trackinghttp "github.com/truckmoov/services-go/internal/tracking/interfaces/http"
	"github.com/truckmoov/services-go/pkg/alert"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
)

type serverDeps struct {
	cfg         config.Config
	log         *slog.Logger
	bus         eventbus.EventBus
	redis       *redisstore.Store
	warmup      *application.Warmup
	gate        *application.IngestGate
	gateMetrics *infrastructure.PrometheusGateMetrics
	access      *identity.AccessClient
	userTokens  *identity.UserTokenVerifier
}

func newHTTPHandler(d serverDeps, handler *trackinghttp.Handler) http.Handler {
	mux := http.NewServeMux()
	routes := httpx.NewRoutes(mux, d.cfg.PortalEnforced, d.log, httpx.RefusalPublisher(d.bus, "tracking")).EnforcePermissions(d.cfg.PermissionsEnforced)
	handler.RegisterRoutes(routes)

	public := []httpx.Audience{httpx.Public}
	metrics := httpx.NewMetrics(d.cfg.ServiceName)
	routes.Handle("/metrics", public, httpx.None(), d.gateMetrics.Handler(metrics.Handler()))
	ready := readiness(d)
	routes.Handle("/ready", public, httpx.None(), ready)
	routes.Handle("/tracking/ready", public, httpx.None(), ready)

	h := metrics.Middleware(mux)
	// Kong answers CORS in every deployed environment; a local run without Kong turns it on here.
	if d.cfg.CORSEnabled {
		h = httpx.WithCORS(h, d.cfg.CORSOrigins)
	}
	h = httpx.WithRateLimit(h, d.cfg.RateLimitRPS, d.cfg.RateLimitBurst)
	h = httpx.WithAuthContext(httpx.WithServiceCallers(httpx.WithCurrentAccess(h, d.access), d.cfg.ServiceTokenVerifier(), httpx.ServiceRoles{
		"fleet": "ENTERPRISE_ADMIN",
		"auth":  "ENTERPRISE_ADMIN",
	}), d.userTokens)
	h = httpx.WithErrorAlerts(h, alert.NewNtfyClient(d.cfg.NtfyErrorTopicURL, d.cfg.NtfyErrorAuthToken), httpx.NewRecentRequests(3), d.cfg.ServiceName)
	return httpx.WithLogging(h, d.log)
}

func readiness(d serverDeps) http.HandlerFunc {
	return httpx.ReadinessHandler("tracking",
		httpx.ReadinessCheck{Name: "nats", Probe: d.bus.Ping},
		httpx.ReadinessCheck{Name: "redis", Probe: func(context.Context) error { return d.redis.Ping() }},
		httpx.ReadinessCheck{Name: "identity-snapshot", Probe: func(context.Context) error {
			if !d.warmup.Ready() {
				return errors.New("device identities not loaded yet")
			}
			return nil
		}},
		httpx.ReadinessCheck{Name: "suspension-gate", Probe: func(context.Context) error {
			if !d.gate.Ready() {
				return errors.New("suspension lists not loaded yet")
			}
			return nil
		}},
	)
}

func warnIfIngestUnguarded(cfg config.Config, openIngest bool, log *slog.Logger) {
	if cfg.GPSAPIKey != "" {
		return
	}
	if openIngest && !cfg.IsProduction() {
		log.Warn("ingest_unauthenticated", "detail", "GPS_API_KEY is unset and ALLOW_UNAUTHENTICATED_INGEST=true; ingest is open")
		return
	}
	log.Error("gps_api_key_unset", "detail", "GPS_API_KEY is unset; all ingest is refused with 503 until it is set")
}
