package main

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	notificationhttp "github.com/truckmoov/services-go/internal/notification/interfaces/http"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/alert"
	"github.com/truckmoov/services-go/pkg/config"
	dbpool "github.com/truckmoov/services-go/pkg/db"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
	"github.com/truckmoov/services-go/pkg/eventbus"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
	"github.com/truckmoov/services-go/pkg/logger"
	"github.com/truckmoov/services-go/pkg/otel"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load("NOTIFICATION", "3003")
	log := logger.New("notification")
	log.Info("jwt_key_id", "key_id", cfg.JWTKeyID)

	if err := cfg.Validate(); err != nil {
		log.Error("config_invalid", "error", err.Error())
		os.Exit(1)
	}
	if cfg.UsingDefaultJWTSecret() {
		log.Warn("jwt_secret_default", "detail", "JWT_SECRET is unset or the default placeholder; set it before running in production")
	}
	serviceCaller := cfg.ServiceCaller()
	userTokens, err := cfg.UserTokenVerifier()
	if err != nil {
		log.Error("user_token_keys_invalid", "error", err.Error())
		os.Exit(1)
	}

	shutdownTelemetry, err := otel.Setup(ctx, "notification", log)
	if err != nil {
		log.Error("otel_setup_failed", "error", err.Error())
		os.Exit(1)
	}
	defer func() {
		_ = shutdownTelemetry(context.Background())
	}()

	postgresDB, err := sql.Open("pgx", cfg.PostgresDSN())
	if err != nil {
		log.Error("postgres_open_failed", "error", err.Error())
		os.Exit(1)
	}
	defer func() {
		_ = postgresDB.Close()
	}()
	dbpool.ConfigurePool(postgresDB)
	if err := postgresDB.PingContext(ctx); err != nil {
		log.Error("postgres_ping_failed", "error", err.Error())
		os.Exit(1)
	}

	// These repositories are used throughout the wiring below. Creating them is
	// cheap and does not touch the database; their EnsureSchema calls are
	// collected so migrations and the safety net run as one startup step under
	// the migration lock.
	conversationRepository := infrastructure.NewPostgresWhatsAppConversationRepository(postgresDB)
	whatsAppAccountRepository := infrastructure.NewPostgresWhatsAppAccountRepository(postgresDB)
	pushDeviceRepository := infrastructure.NewPostgresPushDeviceRepository(postgresDB)
	deliveryLogRepository := infrastructure.NewPostgresDeliveryLogRepository(postgresDB)
	preferencesRepository := infrastructure.NewPostgresNotificationPreferencesRepository(postgresDB)
	instructionOutcomes := infrastructure.NewPostgresInstructionOutcomeRepository(postgresDB)
	campaignRepository := infrastructure.NewPostgresCampaignRepository(postgresDB)
	suppressionRepository := infrastructure.NewPostgresSuppressionRepository(postgresDB)
	smsTemplateRepository := infrastructure.NewPostgresSMSTemplateRepository(postgresDB)
	voiceRepository := infrastructure.NewPostgresVoiceRepository(postgresDB)
	deadLetterRepository := infrastructure.NewPostgresDeadLetterRepository(postgresDB)

	// The first two EnsureSchema calls are fatal; the rest are logged and the
	// service continues without that feature, as before. The instruction
	// outcomes repository is cleared on failure because its wiring treats nil
	// as unavailable.
	ensureSchema := func(ctx context.Context) error {
		fatal := []struct {
			event  string
			schema func(context.Context) error
		}{
			{"conversation_schema_failed", conversationRepository.EnsureSchema},
			{"whatsapp_account_schema_failed", whatsAppAccountRepository.EnsureSchema},
		}
		for _, step := range fatal {
			if err := step.schema(ctx); err != nil {
				log.Error(step.event, "error", err.Error())
				return err
			}
		}
		bestEffort := []struct {
			event  string
			schema func(context.Context) error
		}{
			{"push_devices_schema_failed", pushDeviceRepository.EnsureSchema},
			{"delivery_log_schema_failed", deliveryLogRepository.EnsureSchema},
			{"notification_preferences_schema_failed", preferencesRepository.EnsureSchema},
			{"campaign_schema_failed", campaignRepository.EnsureSchema},
			{"campaign_suppression_schema_failed", suppressionRepository.EnsureSchema},
			{"sms_template_schema_failed", smsTemplateRepository.EnsureSchema},
			{"voice_schema_failed", voiceRepository.EnsureSchema},
		}
		for _, step := range bestEffort {
			if err := step.schema(ctx); err != nil {
				log.Error(step.event, "error", err)
			}
		}
		if err := instructionOutcomes.EnsureSchema(ctx); err != nil {
			log.Error("instruction_outcome_schema_failed", "error", err)
			instructionOutcomes = nil
		}
		if deadLetterRepository != nil {
			// A failed dead-letter schema is best-effort: the staff routes are
			// turned off, the service is not.
			if err := deadLetterRepository.EnsureSchema(ctx); err != nil {
				log.Error("dead_letter_schema_failed", "error", err)
				deadLetterRepository = nil
			}
		}
		return nil
	}

	// Schema migrations and EnsureSchema run under the same advisory lock, so
	// two replicas starting together cannot apply DDL to the same tables at the
	// same time. A migration failure is fatal: the repositories that follow
	// assume the migrated schema.
	if cfg.MigrateOnStart {
		if err := migrate.UpWithCallback(ctx, postgresDB, "notification", migrations.Notification(), migrate.Options{
			LockID:      migrate.LockIDSharedPostgres,
			LockTimeout: cfg.MigrateLockTimeout,
			Logger:      log,
		}, ensureSchema); err != nil {
			log.Error("notification_migrations_failed", "error", err.Error())
			os.Exit(1)
		}
	} else {
		log.Warn("migrations_disabled", "setting", "DB_MIGRATE_ON_START", "race_protection", "off")
		if err := ensureSchema(ctx); err != nil {
			os.Exit(1)
		}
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
		os.Exit(1)
	}
	defer func() {
		_ = bus.Close()
	}()
	activityPublisher := activitylog.NewPublisher(bus)

	redisClient := redisstore.NewStore(cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB)
	outboxRepository := infrastructure.NewRedisOutboxRepository(redisClient)

	var tokenCipher *infrastructure.AESTokenCipher
	if strings.TrimSpace(cfg.WhatsAppAccountEncryptionKey) != "" {
		tokenCipher, err = infrastructure.NewAESTokenCipher(cfg.WhatsAppAccountEncryptionKey)
		if err != nil {
			log.Error("whatsapp_account_cipher_invalid", "error", err.Error())
			os.Exit(1)
		}
	} else if cfg.IsProduction() {
		log.Error("whatsapp_account_cipher_unconfigured", "message", "WHATSAPP_ACCOUNT_ENCRYPTION_KEY is required in production: connected WhatsApp accounts cannot store their tokens without it")
		os.Exit(1)
	} else {
		log.Warn("whatsapp_account_cipher_unconfigured", "message", "set WHATSAPP_ACCOUNT_ENCRYPTION_KEY to enable connected WhatsApp accounts")
	}
	// A nil *AESTokenCipher inside an interface would not compare equal to nil.
	var accountCipher application.WhatsAppTokenCipher
	if tokenCipher != nil {
		accountCipher = tokenCipher
	}

	embeddedSignupProvider := infrastructure.NewMetaWhatsAppEmbeddedSignupProvider(
		cfg.WhatsAppAPIBaseURL,
		cfg.WhatsAppAppID,
		cfg.WhatsAppAppSecret,
	)
	if strings.TrimSpace(cfg.WhatsAppAppID) == "" || strings.TrimSpace(cfg.WhatsAppAppSecret) == "" {
		log.Warn("whatsapp_embedded_signup_unconfigured", "message", "set WHATSAPP_APP_ID and WHATSAPP_APP_SECRET to enable embedded signup")
	}

	whatsAppMessageProvider := infrastructure.NewMetaWhatsAppMessageProvider(
		cfg.WhatsAppAPIBaseURL,
		whatsAppAccountRepository,
		accountCipher,
		cfg.WhatsAppPhoneNumberID,
		cfg.WhatsAppAccessToken,
	)
	// Dotgo directly once its token is here; until then SMS relays through auth.
	var smsMessageProvider infrastructure.SMSMessageProvider = infrastructure.NewAuthSMSMessageProvider(cfg.AuthServiceURL, serviceCaller, nil)
	if strings.TrimSpace(cfg.DotgoTransactionalAPIToken) != "" {
		smsMessageProvider = infrastructure.NewDotgoSMSMessageProvider(infrastructure.DotgoSMSConfig{
			BaseURL:       cfg.DotgoBaseURL,
			AccountID:     cfg.DotgoTransactionalAccountID,
			APIToken:      cfg.DotgoTransactionalAPIToken,
			SenderMask:    cfg.DotgoTransactionalSenderMask,
			CallbackURL:   cfg.DotgoCallbackURL,
			WebhookSecret: cfg.DotgoWebhookSecret,
		}, nil)
		log.Info("sms_provider", "provider", "dotgo")
	} else {
		log.Info("sms_provider", "provider", "auth_relay")
	}
	emailMessageProvider := infrastructure.NewSMTPEmailMessageProvider(
		cfg.SMTPHost,
		cfg.SMTPPort,
		cfg.SMTPUsername,
		cfg.SMTPPassword,
		cfg.SMTPFromAddress,
		cfg.SMTPFromName,
	)
	if strings.TrimSpace(cfg.SMTPHost) == "" || strings.TrimSpace(cfg.SMTPFromAddress) == "" {
		log.Warn("email_provider_unconfigured", "message", "set SMTP_HOST, SMTP_PORT, and SMTP_FROM_ADDRESS before enabling email delivery")
	}
	pushProvider, err := infrastructure.NewFCMPushProvider("", cfg.FCMProjectID, cfg.FCMServiceAccountJSON, pushDeviceRepository, infrastructure.NewRedisEventClaims(redisClient), nil)
	if err != nil {
		log.Error("push_provider_invalid", "error", err.Error())
	}
	if pushProvider == nil {
		log.Warn("push_provider_unconfigured", "message", "set FCM_PROJECT_ID and FCM_SERVICE_ACCOUNT_JSON to enable push notifications")
	}
	messageProvider := infrastructure.NewMultiChannelMessageProvider(whatsAppMessageProvider, smsMessageProvider, emailMessageProvider).WithPush(pushProvider)
	templateProvider := infrastructure.NewMetaWhatsAppTemplateProvider(
		cfg.WhatsAppAPIBaseURL,
		whatsAppAccountRepository,
		accountCipher,
		cfg.WhatsAppBusinessAccountID,
		cfg.WhatsAppAccessToken,
	)
	if cfg.DotgoWebhookSecret == "" {
		log.Warn("sms_receipts_unconfigured", "message", "set DOTGO_WEBHOOK_SECRET to validate Dotgo delivery receipts; auth must also set DOTGO_CALLBACK_URL to this service's /notify/sms/webhook")
	}
	deliveryPublisher := infrastructure.NewDeliveryEventPublisher(bus)
	clock := infrastructure.SystemClock{}
	idGenerator := infrastructure.TimeIDGenerator{}

	usageCharger := infrastructure.NewAuthUsageCharger(cfg.AuthServiceURL, serviceCaller, nil)
	alertSettingsReader := infrastructure.NewAuthAlertSettingsReader(cfg.AuthServiceURL, serviceCaller, nil)

	sendMessageUseCase := application.NewSendMessageUseCase(
		outboxRepository,
		messageProvider,
		deliveryPublisher,
		deliveryLogRepository,
		usageCharger,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	)
	retryMessageUseCase := application.NewRetryMessageUseCase(
		outboxRepository,
		messageProvider,
		deliveryPublisher,
		clock,
		idGenerator,
	).WithCharger(usageCharger)
	connectWhatsAppAccountUseCase := application.NewConnectWhatsAppAccountUseCase(
		whatsAppAccountRepository,
		embeddedSignupProvider,
		accountCipher,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	)
	getWhatsAppAccountUseCase := application.NewGetWhatsAppAccountUseCase(whatsAppAccountRepository, cfg.DefaultTenant)
	whatsAppConnector := application.NewWhatsAppConnector(whatsAppAccountRepository, embeddedSignupProvider, accountCipher, clock, cfg.DefaultTenant)
	disconnectWhatsAppAccountUseCase := application.NewDisconnectWhatsAppAccountUseCase(whatsAppAccountRepository, whatsAppConnector, embeddedSignupProvider, cfg.DefaultTenant)
	createWhatsAppTemplateUseCase := application.NewCreateWhatsAppTemplateUseCase(templateProvider)
	listWhatsAppTemplatesUseCase := application.NewListWhatsAppTemplatesUseCase(templateProvider)
	sendOtherTemplateUseCase := application.NewSendOtherTemplateUseCase(
		outboxRepository,
		conversationRepository,
		templateProvider,
		whatsAppMessageProvider,
		deliveryPublisher,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	).WithCharger(usageCharger)
	sendJobInstructionUseCase := application.NewSendJobInstructionUseCase(
		outboxRepository,
		conversationRepository,
		templateProvider,
		whatsAppMessageProvider,
		deliveryPublisher,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	).WithDeliveryLog(deliveryLogRepository).WithCharger(usageCharger)
	sendWhatsAppTextMessageUseCase := application.NewSendWhatsAppTextMessageUseCase(
		outboxRepository,
		conversationRepository,
		whatsAppMessageProvider,
		deliveryPublisher,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	)
	sendWhatsAppMediaMessageUseCase := application.NewSendWhatsAppMediaMessageUseCase(
		outboxRepository,
		conversationRepository,
		whatsAppMessageProvider,
		deliveryPublisher,
		clock,
		idGenerator,
		cfg.DefaultTenant,
	)
	listWhatsAppConversationsUseCase := application.NewListWhatsAppConversationsUseCase(conversationRepository, clock, cfg.DefaultTenant)
	getWhatsAppConversationUseCase := application.NewGetWhatsAppConversationUseCase(conversationRepository, cfg.DefaultTenant)
	listWhatsAppConversationMessagesUseCase := application.NewListWhatsAppConversationMessagesUseCase(conversationRepository, cfg.DefaultTenant)
	driverStatusRequestSender := infrastructure.NewDispatchDriverStatusRequestSender(cfg.DispatchServiceURL, serviceCaller, nil)
	handleWhatsAppWebhookUseCase := application.NewHandleWhatsAppWebhookUseCase(
		conversationRepository,
		outboxRepository,
		whatsAppAccountRepository,
		messageProvider,
		driverStatusRequestSender,
		deliveryPublisher,
		activityPublisher,
		clock,
		idGenerator,
	).WithCharger(usageCharger)

	if cfg.EventSigningSecret == "" {
		log.Error("event_signing_secret_unset", "message", "set EVENT_SIGNING_SECRET; every notification.send event will be rejected until then")
	}
	consumeNotificationUseCase := application.NewConsumeNotificationUseCase(sendMessageUseCase, cfg.EventSigningSecret, log)
	verified := func(handler eventbus.Handler) eventbus.Handler {
		return eventbus.Verified(handler, cfg.EventSigningSecret, eventbus.VerifyOptions{AcceptUnsigned: cfg.EventAcceptUnsigned}, log)
	}
	eventClaims := infrastructure.NewRedisEventClaims(redisClient)
	tenantContacts := infrastructure.NewAuthTenantContactReader(cfg.AuthServiceURL, serviceCaller, nil)
	notificationPreferences := application.NewNotificationPreferencesUseCase(preferencesRepository, clock)
	consumeJobOfferNotificationUseCase := application.NewConsumeJobOfferNotificationUseCase(sendMessageUseCase, eventClaims, log).
		WithContacts(tenantContacts).
		WithChannels(notificationPreferences, whatsAppAccountRepository)
	adminInbox := infrastructure.NewAuthAdminInbox(cfg.AuthServiceURL, serviceCaller, nil)
	dispatchAlertUseCase := application.NewDispatchAlertUseCase(alertSettingsReader, sendMessageUseCase, adminInbox, eventClaims, log)
	// Platform alerts ride the system tenant, so they are a separate subject
	// from a tenant's own notifications and a separate consumer.
	if _, alertSubErr := bus.Subscribe(ctx, "tm.system.alert.raised", "platform-alerts", verified(dispatchAlertUseCase.Handle)); alertSubErr != nil {
		log.Error("platform_alert_subscribe_failed", "error", alertSubErr)
	}

	if _, subErr := bus.Subscribe(ctx, "tm.*.notification.send", "notification-send", consumeNotificationUseCase.Handle); subErr != nil {
		log.Warn("notification_subscribe_failed", "error", subErr.Error())
	}
	if _, subErr := bus.Subscribe(ctx, "tm.*.job.offer.created", "job-offer-created-notifications", verified(consumeJobOfferNotificationUseCase.Handle)); subErr != nil {
		log.Error("job_offer_created_subscribe_failed", "error", subErr.Error())
	}
	if _, subErr := bus.Subscribe(ctx, "tm.*.job.offer.responded", "job-offer-responded-notifications", verified(consumeJobOfferNotificationUseCase.Handle)); subErr != nil {
		log.Error("job_offer_responded_subscribe_failed", "error", subErr.Error())
	}

	if pushProvider != nil {
		wirePushFanout(ctx, bus, verified, log, application.NewPushFanout(
			sendMessageUseCase,
			infrastructure.NewAuthPushRecipientReader(cfg.AuthServiceURL, serviceCaller, nil),
			infrastructure.NewFleetVehicleScopeReader(cfg.FleetServiceURL, serviceCaller, nil),
			pushDeviceRepository,
			eventClaims,
			infrastructure.NewRedisPushCounter(redisClient),
			application.PushLimits{
				CoalesceWindow: time.Duration(cfg.PushCoalesceWindowSeconds) * time.Second,
				UserCap:        cfg.PushUserCap,
				UserCapWindow:  time.Duration(cfg.PushUserCapWindowSeconds) * time.Second,
			},
			log,
		))
	}

	fleetDrivers := infrastructure.NewFleetDriverLookupClient(cfg.FleetServiceURL, serviceCaller, nil)
	wireDriverJobInstruction(ctx, driverJobInstructionWiring{
		bus:      bus,
		verified: verified,
		log:      log,
		outcomes: instructionOutcomeOutbox(instructionOutcomes),
		deps: application.DriverJobInstructionDeps{
			Text:          sendMessageUseCase,
			Template:      sendJobInstructionUseCase,
			Conversations: conversationRepository,
			Recorder:      application.NewInstructionConversationRecorder(conversationRepository, clock, idGenerator),
			Contacts:      fleetDrivers,
			Outbox:        outboxRepository,
			Drivers:       fleetDrivers,
			Charger:       usageCharger,
			Reporter:      infrastructure.NewDispatchDriverInstructionReporter(cfg.DispatchServiceURL, serviceCaller, nil),
			Claims:        eventClaims,
			Clock:         clock,
		},
	})

	listDeliveryLogUseCase := application.NewListDeliveryLogUseCase(deliveryLogRepository)

	createCampaignUseCase := application.NewCreateCampaignUseCase(
		campaignRepository,
		suppressionRepository,
		clock,
		idGenerator,
	)
	sendCampaignUseCase := application.NewSendCampaignUseCase(
		campaignRepository,
		suppressionRepository,
		messageProvider,
		// WhatsApp goes out as a template, which is the only path that returns
		// a provider message id for later receipts to match on.
		whatsAppMessageProvider,
		cfg.WhatsAppTemplateLanguage,
		usageCharger,
		clock,
	).WithPauseNotifier(application.NewEmailCampaignPauseNotifier(sendMessageUseCase, tenantContacts, log))
	listCampaignsUseCase := application.NewListCampaignsUseCase(campaignRepository)
	suppressRecipientUseCase := application.NewSuppressRecipientUseCase(suppressionRepository)

	// Delivery and read receipts already arrive on the WhatsApp webhook, so
	// campaign recipients are updated from the same place rather than a second
	// stream of the same events.
	handleWhatsAppWebhookUseCase = handleWhatsAppWebhookUseCase.WithCampaignReceipts(
		application.NewApplyCampaignReceiptUseCase(campaignRepository, clock),
	)

	// An inbound photo that is not a driver-status reply becomes a waybill in
	// fleet. Reuses the same provider that already downloads/sends WhatsApp
	// media, and the same internal-service-token pattern dispatch uses to call
	// fleet.
	fleetWaybillClient := infrastructure.NewFleetWaybillClient(cfg.FleetServiceURL, serviceCaller, nil)
	handleWhatsAppWebhookUseCase = handleWhatsAppWebhookUseCase.WithAccountRefresher(whatsAppConnector)
	handleWhatsAppWebhookUseCase = handleWhatsAppWebhookUseCase.WithWaybillCapture(
		whatsAppMessageProvider,
		fleetWaybillClient,
	)

	handler := notificationhttp.NewHandler(
		sendMessageUseCase,
		retryMessageUseCase,
		connectWhatsAppAccountUseCase,
		getWhatsAppAccountUseCase,
		disconnectWhatsAppAccountUseCase,
		createWhatsAppTemplateUseCase,
		listWhatsAppTemplatesUseCase,
		sendOtherTemplateUseCase,
		sendJobInstructionUseCase,
		sendWhatsAppTextMessageUseCase,
		sendWhatsAppMediaMessageUseCase,
		listWhatsAppConversationsUseCase,
		getWhatsAppConversationUseCase,
		listWhatsAppConversationMessagesUseCase,
		handleWhatsAppWebhookUseCase,
		listDeliveryLogUseCase,
		activityPublisher,
		clock,
		cfg.WhatsAppWebhookVerifyToken,
		cfg.WhatsAppAppSecret,
	)
	handler = handler.WithWhatsAppConnector(whatsAppConnector)
	platformNotifier := application.NewPlatformMessagingNotifier(conversationRepository, infrastructure.NewPlatformMessagingEventPublisher(bus, clock, idGenerator), clock, log)
	platformTemplateSend := application.NewPlatformTemplateSendUseCase(
		conversationRepository,
		templateProvider,
		whatsAppMessageProvider,
		platformNotifier,
		clock,
		idGenerator,
	)
	handler = handler.WithPlatformOutreach(
		platformTemplateSend,
		application.NewDeleteWhatsAppTemplateUseCase(templateProvider),
	)
	go runWhatsAppTokenSweep(ctx, whatsAppConnector, log)
	handler = handler.WithSMSReceipts(
		application.NewHandleSMSDeliveryReceiptUseCase(outboxRepository, deliveryLogRepository, deliveryPublisher, clock, idGenerator),
		cfg.DotgoWebhookSecret,
	)
	handler = handler.WithInternalSend(application.NewInternalSendUseCase(
		sendMessageUseCase,
		infrastructure.NewRedisKeyClaims(redisClient),
		time.Duration(cfg.OTPDedupWindowSeconds)*time.Second,
		log,
	))
	handler = handler.WithPreferences(notificationPreferences)
	handler = handler.WithPushDevices(application.NewPushDevicesUseCase(pushDeviceRepository, clock))
	if deadLetterRepository != nil {
		handler = handler.WithDeadLetters(wireDeadLetters(ctx, deadLetterWiring{
			bus: bus, verified: verified, log: log, repository: deadLetterRepository, claims: eventClaims, clock: clock, ids: idGenerator,
		}))
	}
	handler = handler.WithCampaigns(
		campaignRepository,
		createCampaignUseCase,
		sendCampaignUseCase,
		listCampaignsUseCase,
		suppressRecipientUseCase,
	)

	accessClient := identity.NewAccessClient(cfg.AuthServiceURL, serviceCaller)
	inbox := wirePlatformMessaging(
		ctx,
		platformMessagingWiring{bus: bus, verified: verified, log: log, clock: clock, ids: idGenerator},
		conversationRepository,
		sendWhatsAppTextMessageUseCase,
		handleWhatsAppWebhookUseCase,
		accessClient,
		platformInboxExtras{
			notifier:     platformNotifier,
			media:        whatsAppMessageProvider,
			templateSend: platformTemplateSend,
			drivers:      infrastructure.NewFleetDriverLookupClient(cfg.FleetServiceURL, serviceCaller, nil),
			voice:        application.NewPlatformVoice(voiceRepository, infrastructure.NullVoiceProvider{}, clock, idGenerator),
			sms:          application.NewPlatformSMSTemplates(smsTemplateRepository, messageProvider, clock, idGenerator),
			runner:       application.NewCampaignRunner(campaignRepository, sendCampaignUseCase, clock),
			campaigns: application.NewPlatformCampaigns(
				campaignRepository,
				createCampaignUseCase,
				application.NewSendCampaignUseCase(campaignRepository, suppressionRepository, messageProvider, whatsAppMessageProvider, cfg.WhatsAppTemplateLanguage, nil, clock),
				templateProvider,
				clock,
			),
		},
	)
	handler = handler.WithPlatformInbox(inbox.queries).WithPlatformInboxTools(inbox.tools)
	if broadcaster, ok := bus.(eventbus.Broadcaster); ok {
		if _, subErr := broadcaster.SubscribeEveryInstance(identity.AccessChangedSubject, func(_ context.Context, e eventbus.EventEnvelope) error {
			if userID, ok := e.Data["userId"].(string); ok {
				accessClient.Forget(userID)
			}
			return nil
		}); subErr != nil {
			log.Warn("access_changed_subscribe_failed", "error", subErr.Error())
		}
	}
	mux := http.NewServeMux()
	routes := httpx.NewRoutes(mux, cfg.PortalEnforced, log, httpx.RefusalPublisher(bus, "notification")).EnforcePermissions(cfg.PermissionsEnforced)
	handler.RegisterRoutes(routes)

	metrics := httpx.NewMetrics(cfg.ServiceName)
	routes.Handle("/metrics", []httpx.Audience{httpx.Public}, httpx.None(), metrics.Handler())

	readiness := httpx.ReadinessHandler("notification",
		httpx.ReadinessCheck{Name: "postgres", Probe: postgresDB.PingContext},
		httpx.ReadinessCheck{Name: "nats", Probe: bus.Ping},
		httpx.ReadinessCheck{Name: "redis", Probe: func(context.Context) error { return redisClient.Ping() }},
	)
	routes.Handle("/ready", []httpx.Audience{httpx.Public}, httpx.None(), readiness)
	routes.Handle("/notify/ready", []httpx.Audience{httpx.Public}, httpx.None(), readiness)

	handlerWithAuth := httpx.WithAuthContext(httpx.WithServiceCallers(httpx.WithCurrentAccess(metrics.Middleware(httpx.AlertRoute(mux)), accessClient), cfg.ServiceTokenVerifier(), httpx.ServiceRoles{
		"auth":     "DISPATCHER",
		"fleet":    "DISPATCHER",
		"dispatch": "DISPATCHER",
	}), userTokens)
	handlerWithAuth = httpx.WithErrorAlerts(handlerWithAuth, alert.NewNtfyClient(cfg.NtfyErrorTopicURL, cfg.NtfyErrorAuthToken), httpx.NewRecentRequests(3), cfg.ServiceName)
	// Kong answers CORS in every deployed environment.
	var handlerWithCORS http.Handler = handlerWithAuth
	if cfg.CORSEnabled {
		handlerWithCORS = httpx.WithCORS(handlerWithCORS, cfg.CORSOrigins)
	}

	if runErr := httpx.Run(ctx, ":"+cfg.Port, httpx.WithLogging(handlerWithCORS, log), log); runErr != nil {
		log.Error("service_stopped", "error", runErr.Error())
		os.Exit(1)
	}
}
