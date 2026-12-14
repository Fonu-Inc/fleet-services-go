package main

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	notificationhttp "github.com/truckmoov/services-go/internal/notification/interfaces/http"
	"github.com/truckmoov/services-go/pkg/alert"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
)

func (w *wiring) handler(ctx context.Context, m *messaging) *notificationhttp.Handler {
	cfg, repos, p := w.cfg, w.repos, w.providers
	handler := notificationhttp.NewHandler(
		m.send,
		application.NewRetryMessageUseCase(w.outbox, p.message, w.deliveries, w.clock, w.ids).WithCharger(w.charger),
		application.NewConnectWhatsAppAccountUseCase(repos.whatsAppAccounts, p.signup, p.accountCipher, w.clock, w.ids, cfg.DefaultTenant),
		application.NewGetWhatsAppAccountUseCase(repos.whatsAppAccounts, cfg.DefaultTenant),
		application.NewDisconnectWhatsAppAccountUseCase(repos.whatsAppAccounts, m.connector, p.signup, cfg.DefaultTenant),
		application.NewCreateWhatsAppTemplateUseCase(p.template),
		application.NewListWhatsAppTemplatesUseCase(p.template),
		application.NewSendOtherTemplateUseCase(w.outbox, repos.conversations, p.template, p.whatsApp, w.deliveries, w.clock, w.ids, cfg.DefaultTenant).WithCharger(w.charger),
		m.jobInstruction,
		m.whatsAppText,
		m.whatsAppMedia,
		application.NewListWhatsAppConversationsUseCase(repos.conversations, w.clock, cfg.DefaultTenant),
		application.NewGetWhatsAppConversationUseCase(repos.conversations, cfg.DefaultTenant),
		application.NewListWhatsAppConversationMessagesUseCase(repos.conversations, cfg.DefaultTenant),
		m.webhook,
		application.NewListDeliveryLogUseCase(repos.deliveryLog),
		w.activity,
		w.clock,
		cfg.WhatsAppWebhookVerifyToken,
		cfg.WhatsAppAppSecret,
	).
		WithWhatsAppConnector(m.connector).
		WithPlatformOutreach(m.platformTemplate, application.NewDeleteWhatsAppTemplateUseCase(p.template)).
		WithSMSReceipts(
			application.NewHandleSMSDeliveryReceiptUseCase(w.outbox, repos.deliveryLog, w.deliveries, w.clock, w.ids),
			cfg.DotgoWebhookSecret,
		).
		WithInternalSend(application.NewInternalSendUseCase(
			m.send,
			infrastructure.NewRedisKeyClaims(w.redis),
			time.Duration(cfg.OTPDedupWindowSeconds)*time.Second,
			w.log,
		)).
		WithPreferences(m.preferences).
		WithPushDevices(application.NewPushDevicesUseCase(repos.pushDevices, w.clock))
	if repos.deadLetters != nil {
		handler = handler.WithDeadLetters(wireDeadLetters(ctx, deadLetterWiring{
			bus: w.bus, verified: w.verified, log: w.log, repository: repos.deadLetters, claims: w.claims, clock: w.clock, ids: w.ids,
		}))
	}
	handler = handler.WithCampaigns(
		repos.campaigns,
		m.createCampaign,
		m.sendCampaign,
		application.NewListCampaignsUseCase(repos.campaigns),
		application.NewSuppressRecipientUseCase(repos.suppression),
	)

	w.access = identity.NewAccessClient(cfg.AuthServiceURL, w.caller)
	inbox := wirePlatformMessaging(
		ctx,
		platformMessagingWiring{bus: w.bus, verified: w.verified, log: w.log, clock: w.clock, ids: w.ids},
		repos.conversations,
		m.whatsAppText,
		m.webhook,
		w.access,
		platformInboxExtras{
			notifier:     m.platformNotifier,
			media:        p.whatsApp,
			templateSend: m.platformTemplate,
			drivers:      infrastructure.NewFleetDriverLookupClient(cfg.FleetServiceURL, w.caller, nil),
			voice:        application.NewPlatformVoice(repos.voice, infrastructure.NullVoiceProvider{}, w.clock, w.ids),
			sms:          application.NewPlatformSMSTemplates(repos.smsTemplates, p.message, w.clock, w.ids),
			runner:       application.NewCampaignRunner(repos.campaigns, m.sendCampaign, w.clock),
			campaigns: application.NewPlatformCampaigns(
				repos.campaigns,
				m.createCampaign,
				application.NewSendCampaignUseCase(repos.campaigns, repos.suppression, p.message, p.whatsApp, cfg.WhatsAppTemplateLanguage, nil, w.clock),
				p.template,
				w.clock,
			),
		},
	)
	w.subscribeAccessChanges()
	return handler.WithPlatformInbox(inbox.queries).WithPlatformInboxTools(inbox.tools)
}

func (w *wiring) subscribeAccessChanges() {
	broadcaster, ok := w.bus.(eventbus.Broadcaster)
	if !ok {
		return
	}
	if _, err := broadcaster.SubscribeEveryInstance(identity.AccessChangedSubject, func(_ context.Context, e eventbus.EventEnvelope) error {
		w.access.Changed(e.Data)
		return nil
	}); err != nil {
		w.log.Warn("access_changed_subscribe_failed", "error", err.Error())
	}
}

func (w *wiring) httpHandler(handler *notificationhttp.Handler, db *sql.DB, userTokens *identity.UserTokenVerifier) http.Handler {
	cfg := w.cfg
	mux := http.NewServeMux()
	routes := httpx.NewRoutes(mux, cfg.PortalEnforced, w.log, httpx.RefusalPublisher(w.bus, "notification")).EnforcePermissions(cfg.PermissionsEnforced)
	handler.RegisterRoutes(routes)

	metrics := httpx.NewMetrics(cfg.ServiceName)
	routes.Handle("/metrics", []httpx.Audience{httpx.Public}, httpx.None(), metrics.Handler())

	readiness := httpx.ReadinessHandler("notification",
		httpx.ReadinessCheck{Name: "postgres", Probe: db.PingContext},
		httpx.ReadinessCheck{Name: "nats", Probe: w.bus.Ping},
		httpx.ReadinessCheck{Name: "redis", Probe: func(context.Context) error { return w.redis.Ping() }},
	)
	routes.Handle("/ready", []httpx.Audience{httpx.Public}, httpx.None(), readiness)
	routes.Handle("/notify/ready", []httpx.Audience{httpx.Public}, httpx.None(), readiness)

	withAuth := httpx.WithAuthContext(httpx.WithServiceCallers(httpx.WithCurrentAccess(metrics.Middleware(httpx.AlertRoute(mux)), w.access), cfg.ServiceTokenVerifier(), httpx.ServiceRoles{
		"auth":     "DISPATCHER",
		"fleet":    "DISPATCHER",
		"dispatch": "DISPATCHER",
	}), userTokens)
	withAlerts := httpx.WithErrorAlerts(withAuth, alert.NewNtfyClient(cfg.NtfyErrorTopicURL, cfg.NtfyErrorAuthToken), httpx.NewRecentRequests(3), cfg.ServiceName)
	if cfg.CORSEnabled {
		return httpx.WithCORS(withAlerts, cfg.CORSOrigins)
	}
	return withAlerts
}
