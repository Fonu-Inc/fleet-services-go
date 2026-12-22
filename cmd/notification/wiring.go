package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	notificationhttp "github.com/truckmoov/services-go/internal/notification/interfaces/http"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/config"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
)

type wiring struct {
	cfg        config.Config
	log        *slog.Logger
	bus        eventbus.EventBus
	redis      *redisstore.Store
	repos      *repositories
	providers  *providers
	caller     *identity.Caller
	clock      application.Clock
	ids        application.IDGenerator
	outbox     *infrastructure.RedisOutboxRepository
	activity   *activitylog.Publisher
	deliveries *infrastructure.DeliveryEventPublisher
	usage      *infrastructure.MessageUsageEventPublisher
	claims     *infrastructure.RedisEventClaims
	charger    *infrastructure.AuthUsageCharger
	verified   func(eventbus.Handler) eventbus.Handler
	access     *identity.AccessClient
}

type messaging struct {
	send             *application.SendMessageUseCase
	jobInstruction   *application.SendJobInstructionUseCase
	whatsAppText     *application.SendWhatsAppTextMessageUseCase
	whatsAppMedia    *application.SendWhatsAppMediaMessageUseCase
	webhook          *application.HandleWhatsAppWebhookUseCase
	connector        *application.WhatsAppConnector
	preferences      *application.NotificationPreferencesUseCase
	tenantContacts   *infrastructure.AuthTenantContactReader
	createCampaign   *application.CreateCampaignUseCase
	sendCampaign     *application.SendCampaignUseCase
	platformNotifier *application.PlatformMessagingNotifier
	platformTemplate *application.PlatformTemplateSendUseCase
}

func (w *wiring) build(ctx context.Context) *notificationhttp.Handler {
	m := w.messaging()
	w.subscribeConsumers(ctx, m)
	go runWhatsAppTokenSweep(ctx, m.connector, w.log)
	return w.handler(ctx, m)
}

func (w *wiring) messaging() *messaging {
	cfg, repos, p := w.cfg, w.repos, w.providers
	m := &messaging{}
	m.send = application.NewSendMessageUseCase(w.outbox, p.message, w.deliveries, repos.deliveryLog, w.charger, w.clock, w.ids, cfg.DefaultTenant).
		WithEmailDedupe(application.NewEmailDeduper(infrastructure.NewRedisEventClaims(w.redis), cfg.EmailDedupeWindow, cfg.EmailEventDedupeWindow, w.log))
	m.jobInstruction = application.NewSendJobInstructionUseCase(w.outbox, repos.conversations, p.template, p.whatsApp, w.deliveries, w.clock, w.ids, cfg.DefaultTenant).
		WithDeliveryLog(repos.deliveryLog).
		WithCharger(w.charger)
	m.whatsAppText = application.NewSendWhatsAppTextMessageUseCase(w.outbox, repos.conversations, p.whatsApp, w.deliveries, w.clock, w.ids, cfg.DefaultTenant)
	m.whatsAppMedia = application.NewSendWhatsAppMediaMessageUseCase(w.outbox, repos.conversations, p.whatsApp, w.deliveries, w.clock, w.ids, cfg.DefaultTenant)
	m.connector = application.NewWhatsAppConnector(repos.whatsAppAccounts, p.signup, p.accountCipher, w.clock, cfg.DefaultTenant)
	m.preferences = application.NewNotificationPreferencesUseCase(repos.preferences, w.clock)
	m.tenantContacts = infrastructure.NewAuthTenantContactReader(cfg.AuthServiceURL, w.caller, nil)
	m.createCampaign = application.NewCreateCampaignUseCase(repos.campaigns, repos.suppression, w.clock, w.ids)
	m.sendCampaign = application.NewSendCampaignUseCase(repos.campaigns, repos.suppression, p.message, p.whatsApp, cfg.WhatsAppTemplateLanguage, w.charger, w.clock).
		WithPauseNotifier(application.NewEmailCampaignPauseNotifier(m.send, m.tenantContacts, w.log))
	m.webhook = application.NewHandleWhatsAppWebhookUseCase(
		repos.conversations,
		w.outbox,
		repos.whatsAppAccounts,
		p.message,
		infrastructure.NewDispatchDriverStatusRequestSender(cfg.DispatchServiceURL, w.caller, nil),
		w.deliveries,
		w.activity,
		w.clock,
		w.ids,
	).WithCharger(w.charger).
		WithUsagePublisher(w.usage).
		WithCampaignReceipts(application.NewApplyCampaignReceiptUseCase(repos.campaigns, w.clock)).
		WithAccountRefresher(m.connector).
		WithWaybillCapture(p.whatsApp, infrastructure.NewFleetWaybillClient(cfg.FleetServiceURL, w.caller, nil))
	m.platformNotifier = application.NewPlatformMessagingNotifier(repos.conversations, infrastructure.NewPlatformMessagingEventPublisher(w.bus, w.clock, w.ids), w.clock, w.log)
	m.platformTemplate = application.NewPlatformTemplateSendUseCase(repos.conversations, p.template, p.whatsApp, m.platformNotifier, w.clock, w.ids)
	return m
}

func (w *wiring) subscribeConsumers(ctx context.Context, m *messaging) {
	cfg, log := w.cfg, w.log
	if cfg.EventSigningSecret == "" {
		log.Error("event_signing_secret_unset", "message", "set EVENT_SIGNING_SECRET; every notification.send event will be rejected until then")
	}

	alerts := application.NewDispatchAlertUseCase(
		infrastructure.NewAuthAlertSettingsReader(cfg.AuthServiceURL, w.caller, nil),
		m.send,
		infrastructure.NewAuthAdminInbox(cfg.AuthServiceURL, w.caller, nil),
		w.claims,
		log,
	)
	if _, err := w.bus.Subscribe(ctx, "tm.system.alert.raised", "platform-alerts", w.verified(alerts.Handle)); err != nil {
		log.Error("platform_alert_subscribe_failed", "error", err)
	}

	notifications := application.NewConsumeNotificationUseCase(m.send, cfg.EventSigningSecret, log)
	if _, err := w.bus.Subscribe(ctx, "tm.*.notification.send", "notification-send", notifications.Handle); err != nil {
		log.Warn("notification_subscribe_failed", "error", err.Error())
	}

	jobOffers := application.NewConsumeJobOfferNotificationUseCase(m.send, w.claims, log).
		WithContacts(m.tenantContacts).
		WithChannels(m.preferences, w.repos.whatsAppAccounts)
	if _, err := w.bus.Subscribe(ctx, "tm.*.job.offer.created", "job-offer-created-notifications", w.verified(jobOffers.Handle)); err != nil {
		log.Error("job_offer_created_subscribe_failed", "error", err.Error())
	}
	if _, err := w.bus.Subscribe(ctx, "tm.*.job.offer.responded", "job-offer-responded-notifications", w.verified(jobOffers.Handle)); err != nil {
		log.Error("job_offer_responded_subscribe_failed", "error", err.Error())
	}

	var fanoutDevices application.PushDeviceRepository = w.repos.pushDevices
	if w.providers.push == nil {
		fanoutDevices = noPushDevices{w.repos.pushDevices}
	}
	wirePushFanout(ctx, w.bus, w.verified, log, application.NewPushFanout(
		m.send,
		infrastructure.NewAuthPushRecipientReader(cfg.AuthServiceURL, w.caller, nil),
		infrastructure.NewFleetVehicleScopeReader(cfg.FleetServiceURL, w.caller, nil),
		fanoutDevices,
		w.claims,
		infrastructure.NewRedisPushCounter(w.redis),
		application.PushLimits{
			CoalesceWindow: time.Duration(cfg.PushCoalesceWindowSeconds) * time.Second,
			UserCap:        cfg.PushUserCap,
			UserCapWindow:  time.Duration(cfg.PushUserCapWindowSeconds) * time.Second,
		},
		log,
	))

	fleetDrivers := infrastructure.NewFleetDriverLookupClient(cfg.FleetServiceURL, w.caller, nil)
	wireDriverJobInstruction(ctx, driverJobInstructionWiring{
		bus:      w.bus,
		verified: w.verified,
		log:      log,
		outcomes: instructionOutcomeOutbox(w.repos.instructionOutcomes),
		deps: application.DriverJobInstructionDeps{
			Text:          m.send,
			Template:      m.jobInstruction,
			Conversations: w.repos.conversations,
			Recorder:      application.NewInstructionConversationRecorder(w.repos.conversations, w.clock, w.ids),
			Contacts:      fleetDrivers,
			Outbox:        w.outbox,
			Drivers:       fleetDrivers,
			Charger:       w.charger,
			Reporter:      infrastructure.NewDispatchDriverInstructionReporter(cfg.DispatchServiceURL, w.caller, nil),
			Claims:        w.claims,
			Clock:         w.clock,
		},
	})
}
