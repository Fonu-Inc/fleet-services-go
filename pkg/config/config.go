package config

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const defaultJWTSecret = "replace-me"

// Mirrors migrate.DefaultLockTimeout without importing goose into config.
const defaultMigrateLockTimeout = 5 * time.Minute

type Config struct {
	ServiceName                    string
	Environment                    string
	Port                           string
	NATSURL                        string
	NATSStream                     string
	NATSUser                       string
	NATSPassword                   string
	NATSNotificationStream         string
	NATSNotificationStreamReplicas int
	NATSNotificationStreamMaxBytes int
	DefaultTenant                  string
	JWTSecret                      string
	UserTokenPublicKeys            string
	LegacyTokensAccepted           bool
	ServiceTokenDir                string
	ServiceAuthDevSecret           string
	PortalEnforced                 bool
	PermissionsEnforced            bool
	JWTKeyID                       string
	PostgresHost                   string
	PostgresPort                   string
	PostgresUser                   string
	PostgresPassword               string
	PostgresDB                     string
	PostgresSSLMode                string
	// Off is the escape hatch for a bad migration, and also drops the lock around EnsureSchema.
	MigrateOnStart        bool
	MigrateLockTimeout    time.Duration
	migrateLockTimeoutErr error
	TimescaleHost         string
	TimescalePort         string
	TimescaleUser         string
	TimescalePassword     string
	TimescaleDB           string
	TimescaleSSLMode      string
	RedisAddr             string
	RedisPassword         string
	RedisDB               string
	RedisTLS              bool
	CORSOrigins           []string
	// Off when deployed: Kong answers CORS, and two Allow-Origin values make browsers reject the response.
	CORSEnabled                  bool
	MaxAccuracyM                 float64
	MaxSpeedKPH                  float64
	TelemetryAsyncInflight       int
	TelemetryRetentionDays       int
	HistoryTTLSeconds            int
	LatestTTLSeconds             int
	IMEIIdentityTTLSeconds       int
	SIMTTLSeconds                int
	TrackingGateEnabled          bool
	TrackingGateReloadSeconds    int
	StatusTimeoutSeconds         int
	GPSAPIKey                    string
	RateLimitRPS                 int
	RateLimitBurst               int
	WhatsAppAPIBaseURL           string
	WhatsAppAppID                string
	EventSigningSecret           string
	EventAcceptUnsigned          bool
	WhatsAppAppSecret            string
	WhatsAppTemplateLanguage     string
	WhatsAppAccountEncryptionKey string
	NotificationServiceURL       string
	DispatchServiceURL           string
	AuthServiceURL               string
	WhatsAppAccessToken          string
	WhatsAppPhoneNumberID        string
	WhatsAppBusinessAccountID    string
	WhatsAppWebhookVerifyToken   string
	DotgoWebhookSecret           string
	DotgoBaseURL                 string
	DotgoTransactionalAccountID  string
	DotgoTransactionalAPIToken   string
	DotgoTransactionalSenderMask string
	DotgoCallbackURL             string
	OTPDedupWindowSeconds        int
	SMTPHost                     string
	SMTPPort                     int
	SMTPUsername                 string
	SMTPPassword                 string
	SMTPFromAddress              string
	SMTPFromName                 string
	RouteSolverAddr              string
	RouteSolverTLS               bool
	RouteSolverAuthToken         string
	ValhallaURL                  string
	ActiveJobsMapCacheSeconds    int
	NtfyErrorTopicURL            string
	NtfyErrorAuthToken           string
	FleetServiceURL              string

	RoadMatchEnabled            bool
	RoadMatchMinSpeedKPH        float64
	RoadMatchTracePoints        int
	RoadMatchMaxTraceAgeSeconds int
	RoadMatchTimeoutSeconds     int
	RoadMatchConcurrency        int

	FCMProjectID              string
	FCMServiceAccountJSON     string
	PushCoalesceWindowSeconds int
	PushUserCap               int
	PushUserCapWindowSeconds  int
	EmailDedupeWindow         time.Duration
	EmailEventDedupeWindow    time.Duration
	emailDedupeErr            error
}

func Load(serviceName, defaultPort string) Config {
	migrateLockTimeout, migrateLockTimeoutErr := getEnvDuration("DB_MIGRATE_LOCK_TIMEOUT", defaultMigrateLockTimeout)
	emailDedupeWindow, emailDedupeWindowErr := getEnvDuration("EMAIL_DEDUPE_WINDOW", 10*time.Minute)
	emailEventDedupeWindow, emailEventDedupeWindowErr := getEnvDuration("EMAIL_EVENT_DEDUPE_WINDOW", 24*time.Hour)
	return Config{
		ServiceName:                    serviceName,
		Environment:                    normalizeEnv(getFirstEnv([]string{"APP_ENV", "ENV", "GO_ENV"}, "development")),
		Port:                           getEnv(serviceName+"_PORT", defaultPort),
		NATSURL:                        getEnv("NATS_URL", "nats://localhost:4222"),
		NATSStream:                     getEnv("NATS_STREAM", "truckmoov_events"),
		NATSUser:                       getEnv("NATS_USER", ""),
		NATSPassword:                   getEnv("NATS_PASSWORD", ""),
		NATSNotificationStream:         getEnv("NATS_NOTIFICATION_STREAM", ""),
		NATSNotificationStreamReplicas: getEnvInt("NATS_NOTIFICATION_STREAM_REPLICAS", 1),
		NATSNotificationStreamMaxBytes: getEnvInt("NATS_NOTIFICATION_STREAM_MAX_BYTES", 512<<20),
		DefaultTenant:                  getEnv("DEFAULT_TENANT", "default"),
		JWTSecret:                      getEnv("JWT_SECRET", defaultJWTSecret),
		UserTokenPublicKeys:            getEnv("USER_TOKEN_PUBLIC_KEYS", ""),
		LegacyTokensAccepted:           getEnvBoolStrict("LEGACY_TOKENS_ACCEPTED", false),
		ServiceTokenDir:                getEnv("SERVICE_TOKEN_DIR", "/var/run/secrets/truckmoov/service-tokens"),
		ServiceAuthDevSecret:           getEnv("SERVICE_AUTH_DEV_SECRET", ""),
		PortalEnforced:                 getEnvEnforce("PORTAL_ENFORCEMENT"),
		PermissionsEnforced:            getEnvEnforce("PERMISSION_ENFORCEMENT"),
		JWTKeyID:                       getEnv("JWT_KEY_ID", "unset"),
		PostgresHost:                   getEnv("POSTGRES_HOST", "localhost"),
		PostgresPort:                   getEnv("POSTGRES_PORT", "5432"),
		PostgresUser:                   getEnv("POSTGRES_USER", "truckmoov"),
		PostgresPassword:               getEnv("POSTGRES_PASSWORD", "truckmoov"),
		PostgresDB:                     getEnv("POSTGRES_DB", "truckmoov"),
		PostgresSSLMode:                getEnv("POSTGRES_SSLMODE", "disable"),
		MigrateOnStart:                 getEnvBoolStrict("DB_MIGRATE_ON_START", true),
		MigrateLockTimeout:             migrateLockTimeout,
		migrateLockTimeoutErr:          migrateLockTimeoutErr,
		TimescaleHost:                  getEnv("TIMESCALE_HOST", "localhost"),
		TimescalePort:                  getEnv("TIMESCALE_PORT", "5433"),
		TimescaleUser:                  getEnv("TIMESCALE_USER", "truckmoov"),
		TimescalePassword:              getEnv("TIMESCALE_PASSWORD", "truckmoov"),
		TimescaleDB:                    getEnv("TIMESCALE_DB", "telemetry"),
		TimescaleSSLMode:               getEnv("TIMESCALE_SSLMODE", "disable"),
		RedisAddr:                      getEnv("REDIS_ADDR", "localhost:6380"),
		RedisPassword:                  getEnv("REDIS_PASSWORD", ""),
		RedisDB:                        getEnv("REDIS_DB", "0"),
		RedisTLS:                       getEnvBoolStrict("REDIS_TLS", false),
		MaxAccuracyM:                   getEnvFloat("TELEMETRY_MAX_ACCURACY_M", 500.0),
		MaxSpeedKPH:                    getEnvFloat("TELEMETRY_MAX_SPEED_KPH", 250.0),
		TelemetryAsyncInflight:         getEnvInt("TELEMETRY_ASYNC_INFLIGHT", 8),
		TelemetryRetentionDays:         getEnvInt("TELEMETRY_RETENTION_DAYS", 14),
		HistoryTTLSeconds:              getEnvInt("TRACKING_HISTORY_TTL_SECONDS", 7*24*3600),
		RoadMatchEnabled:               getEnvBoolStrict("TRACKING_ROAD_MATCH_ENABLED", false),
		RoadMatchMinSpeedKPH:           getEnvFloat("TRACKING_ROAD_MATCH_MIN_SPEED_KPH", 20),
		RoadMatchTracePoints:           getEnvInt("TRACKING_ROAD_MATCH_TRACE_POINTS", 8),
		RoadMatchMaxTraceAgeSeconds:    getEnvInt("TRACKING_ROAD_MATCH_MAX_TRACE_AGE_SECONDS", 180),
		RoadMatchTimeoutSeconds:        getEnvInt("TRACKING_ROAD_MATCH_TIMEOUT_SECONDS", 3),
		RoadMatchConcurrency:           getEnvInt("TRACKING_ROAD_MATCH_CONCURRENCY", 4),
		LatestTTLSeconds:               getEnvInt("TRACKING_LATEST_TTL_SECONDS", 30*24*3600),
		IMEIIdentityTTLSeconds:         getEnvInt("TRACKING_IMEI_IDENTITY_TTL_SECONDS", 90*24*3600),
		SIMTTLSeconds:                  getEnvInt("TRACKING_SIM_TTL_SECONDS", 90*24*3600),
		TrackingGateEnabled:            getEnvBoolStrict("TRACKING_GATE_ENABLED", true),
		TrackingGateReloadSeconds:      getEnvInt("TRACKING_GATE_RELOAD_SECONDS", 60),
		StatusTimeoutSeconds:           getEnvInt("TRACKING_STATUS_TIMEOUT_SECONDS", 600),
		GPSAPIKey:                      getEnv("GPS_API_KEY", ""),
		RateLimitRPS:                   getEnvInt("RATE_LIMIT_RPS", 100),
		RateLimitBurst:                 getEnvInt("RATE_LIMIT_BURST", 200),
		WhatsAppAPIBaseURL:             getEnv("WHATSAPP_API_BASE_URL", "https://graph.facebook.com/v23.0"),
		WhatsAppAppID:                  getEnv("WHATSAPP_APP_ID", ""),
		EventSigningSecret:             getEnv("EVENT_SIGNING_SECRET", ""),
		EventAcceptUnsigned:            getEnvBoolStrict("EVENT_ACCEPT_UNSIGNED", false),
		WhatsAppAppSecret:              getEnv("WHATSAPP_APP_SECRET", ""),
		WhatsAppTemplateLanguage:       getEnv("WHATSAPP_TEMPLATE_LANGUAGE", "en"),
		WhatsAppAccountEncryptionKey:   getEnv("WHATSAPP_ACCOUNT_ENCRYPTION_KEY", ""),
		NotificationServiceURL:         getEnv("NOTIFICATION_SERVICE_URL", "http://localhost:3003"),
		DispatchServiceURL:             getEnv("DISPATCH_SERVICE_URL", "http://localhost:3005"),
		// Not localhost: an unset variable must not leave the wallet uncharged.
		AuthServiceURL:               getEnv("AUTH_SERVICE_URL", "http://auth-service:3001"),
		WhatsAppAccessToken:          getEnv("WHATSAPP_ACCESS_TOKEN", ""),
		WhatsAppPhoneNumberID:        getFirstEnv([]string{"WHATSAPP_PHONE_NUMBER_ID", "WHATSAPP_BUSINESS_NUMBER_ID"}, ""),
		WhatsAppBusinessAccountID:    getFirstEnv([]string{"WHATSAPP_BUSINESS_ACCOUNT_ID", "WHATSAPP_WABA_ID"}, ""),
		WhatsAppWebhookVerifyToken:   getFirstEnv([]string{"WHATSAPP_WEBHOOK_VERIFY_TOKEN", "WEBHOOK_VERIFY_TOKEN"}, ""),
		DotgoWebhookSecret:           getEnv("DOTGO_WEBHOOK_SECRET", ""),
		DotgoBaseURL:                 getEnv("DOTGO_BASE_URL", ""),
		DotgoTransactionalAccountID:  getEnv("DOTGO_TRANSACTIONAL_ACCOUNT_ID", ""),
		DotgoTransactionalAPIToken:   getEnv("DOTGO_TRANSACTIONAL_API_TOKEN", ""),
		DotgoTransactionalSenderMask: getEnv("DOTGO_TRANSACTIONAL_SENDER_MASK", "FONU"),
		DotgoCallbackURL:             getEnv("DOTGO_CALLBACK_URL", ""),
		OTPDedupWindowSeconds:        getEnvInt("OTP_DEDUP_WINDOW_S", 45),
		SMTPHost:                     getEnv("SMTP_HOST", ""),
		SMTPPort:                     getEnvInt("SMTP_PORT", 465),
		SMTPUsername:                 getEnv("SMTP_USERNAME", ""),
		SMTPPassword:                 getEnv("SMTP_PASSWORD", ""),
		// MAIL_FROM is what auth's mailer reads, so both send from one address.
		SMTPFromAddress:           getFirstEnv([]string{"MAIL_FROM", "SMTP_FROM_ADDRESS"}, ""),
		SMTPFromName:              getEnv("SMTP_FROM_NAME", "FleetPro"),
		RouteSolverAddr:           getEnv("ROUTE_SOLVER_ADDR", ""),
		RouteSolverTLS:            getEnvBoolStrict("ROUTE_SOLVER_TLS", false),
		RouteSolverAuthToken:      getEnv("ROUTE_SOLVER_AUTH_TOKEN", ""),
		ValhallaURL:               getEnv("VALHALLA_URL", "http://valhalla:8002"),
		ActiveJobsMapCacheSeconds: getEnvInt("ACTIVE_JOBS_MAP_CACHE_SECONDS", 300),
		NtfyErrorTopicURL:         getEnv("NTFY_ERROR_TOPIC_URL", ""),
		NtfyErrorAuthToken:        getEnv("NTFY_ERROR_AUTH_TOKEN", ""),
		FleetServiceURL:           getEnv("FLEET_SERVICE_URL", "http://fleet-service:3002"),
		CORSEnabled:               getEnvBoolStrict("SERVICE_CORS_ENABLED", false),
		CORSOrigins: parseCSVEnv(
			"CORS_ALLOWED_ORIGINS",
			"http://localhost:5173,http://127.0.0.1:5173,http://localhost:8000,http://127.0.0.1:8000",
		),

		FCMProjectID:              getEnv("FCM_PROJECT_ID", ""),
		FCMServiceAccountJSON:     getEnv("FCM_SERVICE_ACCOUNT_JSON", ""),
		PushCoalesceWindowSeconds: getEnvInt("PUSH_COALESCE_WINDOW_SECONDS", 600),
		PushUserCap:               getEnvInt("PUSH_USER_CAP", 8),
		PushUserCapWindowSeconds:  getEnvInt("PUSH_USER_CAP_WINDOW_SECONDS", 600),
		EmailDedupeWindow:         emailDedupeWindow,
		EmailEventDedupeWindow:    emailEventDedupeWindow,
		emailDedupeErr:            errors.Join(emailDedupeWindowErr, emailEventDedupeWindowErr),
	}
}

func (c Config) IsProduction() bool {
	return c.Environment == "production" || c.Environment == "prod"
}

func (c Config) UsingDefaultJWTSecret() bool {
	secret := strings.TrimSpace(c.JWTSecret)
	return secret == "" || secret == defaultJWTSecret
}

func (c Config) Validate() error {
	if c.IsProduction() && c.UsingDefaultJWTSecret() {
		return fmt.Errorf("JWT_SECRET must be set to a non-default value in production (APP_ENV=%s)", c.Environment)
	}
	if c.migrateLockTimeoutErr != nil {
		return c.migrateLockTimeoutErr
	}
	return c.emailDedupeErr
}
