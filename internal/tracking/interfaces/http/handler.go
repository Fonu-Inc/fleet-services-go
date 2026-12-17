package trackinghttp

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/truckmoov/services-go/internal/tracking/application"
	trackingws "github.com/truckmoov/services-go/internal/tracking/interfaces/ws"
	"github.com/truckmoov/services-go/pkg/activitylog"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
)

const maxJSONBodyBytes = 1 << 20

type activityPublisher interface {
	Publish(ctx context.Context, command activitylog.PublishCommand) error
}

type Handler struct {
	ingestLocationUseCase       *application.IngestLocationUseCase
	publishAlertUseCase         *application.PublishAlertUseCase
	trackingQueryUseCase        *application.TrackingQueryUseCase
	deviceTelemetryQueryUseCase atomic.Pointer[application.DeviceTelemetryQueryUseCase]
	tripStats                   atomic.Pointer[application.TripStatsUseCase]
	vehicleTrace                atomic.Pointer[application.VehicleTraceUseCase]
	gpsAPIKey                   string
	activityPublisher           activityPublisher
	wsBridge                    *trackingws.Bridge
	gate                        *application.IngestGate
	rate                        *application.MessageRate
	quarantine                  *application.Quarantine
	allowOpenIngest             bool
	missingIMEI                 atomic.Int64
	scopeReader                 vehicleScopeReader
}

func NewHandler(
	ingestLocationUseCase *application.IngestLocationUseCase,
	publishAlertUseCase *application.PublishAlertUseCase,
	trackingQueryUseCase *application.TrackingQueryUseCase,
	deviceTelemetryQueryUseCase *application.DeviceTelemetryQueryUseCase,
	gpsAPIKey string,
	userTokens *identity.UserTokenVerifier,
	ap activityPublisher,
) *Handler {
	h := &Handler{
		ingestLocationUseCase: ingestLocationUseCase,
		publishAlertUseCase:   publishAlertUseCase,
		trackingQueryUseCase:  trackingQueryUseCase,
		gpsAPIKey:             gpsAPIKey,
		activityPublisher:     ap,
		wsBridge:              trackingws.NewBridge(ingestLocationUseCase, publishAlertUseCase, userTokens),
	}
	return h.WithDeviceTelemetryQuery(deviceTelemetryQueryUseCase)
}

// The telemetry With* setters are safe to call while serving, so Timescale can be wired in once it is reachable.
func (h *Handler) WithDeviceTelemetryQuery(query *application.DeviceTelemetryQueryUseCase) *Handler {
	h.deviceTelemetryQueryUseCase.Store(query)
	return h
}

func (h *Handler) WithQuarantine(quarantine *application.Quarantine) *Handler {
	h.quarantine = quarantine
	return h
}

// WithOpenIngest lets ingest run with no GPS_API_KEY. Dev only.
func (h *Handler) WithOpenIngest(allow bool) *Handler {
	h.allowOpenIngest = allow
	return h
}

func (h *Handler) WithVehicleTrace(trace *application.VehicleTraceUseCase) *Handler {
	h.vehicleTrace.Store(trace)
	return h
}

func (h *Handler) WithTripStats(tripStats *application.TripStatsUseCase) *Handler {
	h.tripStats.Store(tripStats)
	return h
}

func (h *Handler) WithGate(gate *application.IngestGate) *Handler {
	h.gate = gate
	return h
}

func (h *Handler) WithMessageRate(rate *application.MessageRate) *Handler {
	h.rate = rate
	return h
}

func (h *Handler) RegisterRoutes(routes *httpx.Routes) {
	public := []httpx.Audience{httpx.Public}
	tenant := []httpx.Audience{httpx.Tenant}
	tenantOrService := []httpx.Audience{httpx.Tenant, httpx.Service}
	service := []httpx.Audience{httpx.Service}

	routes.HandleFunc("/tracking/health", public, httpx.None(), h.health)
	routes.HandleFunc("/tracking/docs", public, httpx.None(), h.docsUI)
	routes.HandleFunc("/tracking/docs/openapi.json", public, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/docs/tracking", public, httpx.None(), h.docsUI)
	routes.HandleFunc("/docs/tracking/openapi.json", public, httpx.None(), h.docsOpenAPI)
	routes.Handle("/tracking/ingest", public, httpx.None(), h.withAPIKey(http.HandlerFunc(h.ingest)))
	routes.Handle("/tracking/ingest/vendor/", public, httpx.None(), h.withAPIKey(http.HandlerFunc(h.ingestVendor)))
	routes.HandleFunc("/tracking/alerts", tenant, httpx.On("tenant.alerts"), h.alert)
	routes.HandleFunc("/tracking/vehicles", tenantOrService, httpx.On("tenant.tracking"), h.listVehicles)
	routes.HandleFunc("/tracking/vehicles/", tenant, httpx.On("tenant.tracking"), h.vehiclesResource)
	routes.HandleFunc("/tracking/trips/stats", tenant, httpx.On("tenant.tracking"), h.tripStatsHandler)
	routes.HandleFunc("/tracking/insights/daily", tenantOrService, httpx.On("tenant.tracking"), h.dailyDrivingHandler)
	routes.HandleFunc("/tracking/devices/", tenant, httpx.On("tenant.devices"), h.deviceResource)
	routes.HandleFunc("/tracking/ws", []httpx.Audience{httpx.Admin}, httpx.On("admin.devices"), h.wsBridge.ServeHTTP)
	routes.HandleFunc("/tracking/internal/gate/blocked-devices", service, httpx.None(), h.blockedDevices)
	routes.HandleFunc("/tracking/internal/quarantine", service, httpx.None(), h.quarantineList)
	routes.HandleFunc("/tracking/internal/quarantine/", service, httpx.None(), h.quarantineAction)
	routes.HandleFunc("/tracking/internal/messages/hourly", service, httpx.None(), h.messagesHourly)
	routes.HandleFunc("/health", public, httpx.None(), h.health)
}

func (h *Handler) withAPIKey(next http.Handler) http.Handler {
	return httpx.WithAPIKey(next, h.gpsAPIKey, h.allowOpenIngest)
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteSuccess(w, http.StatusOK, "ok", map[string]any{"service": "tracking"})
}

func allowMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method != method {
		httpx.WriteError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

func requireTenant(w http.ResponseWriter, r *http.Request) (string, bool) {
	tenantID := strings.TrimSpace(httpx.TenantIDFromRequest(r))
	if tenantID == "" {
		httpx.WriteError(w, http.StatusUnauthorized, "authenticated tenant context is required")
		return "", false
	}
	return tenantID, true
}

func rejectClientTenantQuery(w http.ResponseWriter, r *http.Request) bool {
	query := r.URL.Query()
	for _, name := range []string{"tenant_id", "tenantId"} {
		if _, ok := query[name]; ok {
			httpx.WriteError(w, http.StatusBadRequest, name+" must not be supplied; tenant context is derived from the access token")
			return true
		}
	}
	return false
}

func (h *Handler) publishActivity(r *http.Request, command activitylog.PublishCommand) {
	if h.activityPublisher == nil {
		return
	}
	if claims, ok := httpx.ClaimsFromRequest(r); ok && claims != nil {
		if command.ActorID == "" {
			command.ActorID = strings.TrimSpace(claims.Subject)
		}
		if command.ActorRole == "" {
			command.ActorRole = strings.TrimSpace(claims.Role)
		}
	}
	if err := h.activityPublisher.Publish(r.Context(), command); err != nil {
		slog.Warn("activity_publish_failed", "action", command.Action, "entity_id", command.EntityID, "error", err.Error())
	}
}
