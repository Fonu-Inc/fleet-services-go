package main

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	"github.com/truckmoov/services-go/pkg/config"
	dbpool "github.com/truckmoov/services-go/pkg/db"
	"github.com/truckmoov/services-go/pkg/db/migrate"
	"github.com/truckmoov/services-go/pkg/db/migrations"
)

type repositories struct {
	conversations       *infrastructure.PostgresWhatsAppConversationRepository
	whatsAppAccounts    *infrastructure.PostgresWhatsAppAccountRepository
	pushDevices         *infrastructure.PostgresPushDeviceRepository
	deliveryLog         *infrastructure.PostgresDeliveryLogRepository
	preferences         *infrastructure.PostgresNotificationPreferencesRepository
	instructionOutcomes *infrastructure.PostgresInstructionOutcomeRepository
	campaigns           *infrastructure.PostgresCampaignRepository
	suppression         *infrastructure.PostgresSuppressionRepository
	smsTemplates        *infrastructure.PostgresSMSTemplateRepository
	voice               *infrastructure.PostgresVoiceRepository
	deadLetters         *infrastructure.PostgresDeadLetterRepository
}

func openPostgres(ctx context.Context, cfg config.Config, log *slog.Logger) (*sql.DB, error) {
	db, err := sql.Open("pgx", cfg.PostgresDSN())
	if err != nil {
		log.Error("postgres_open_failed", "error", err.Error())
		return nil, err
	}
	dbpool.ConfigurePool(db)
	if err := db.PingContext(ctx); err != nil {
		log.Error("postgres_ping_failed", "error", err.Error())
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func newRepositories(db *sql.DB) *repositories {
	return &repositories{
		conversations:       infrastructure.NewPostgresWhatsAppConversationRepository(db),
		whatsAppAccounts:    infrastructure.NewPostgresWhatsAppAccountRepository(db),
		pushDevices:         infrastructure.NewPostgresPushDeviceRepository(db),
		deliveryLog:         infrastructure.NewPostgresDeliveryLogRepository(db),
		preferences:         infrastructure.NewPostgresNotificationPreferencesRepository(db),
		instructionOutcomes: infrastructure.NewPostgresInstructionOutcomeRepository(db),
		campaigns:           infrastructure.NewPostgresCampaignRepository(db),
		suppression:         infrastructure.NewPostgresSuppressionRepository(db),
		smsTemplates:        infrastructure.NewPostgresSMSTemplateRepository(db),
		voice:               infrastructure.NewPostgresVoiceRepository(db),
		deadLetters:         infrastructure.NewPostgresDeadLetterRepository(db),
	}
}

type schemaStep struct {
	event  string
	schema func(context.Context) error
}

func (r *repositories) ensureSchema(log *slog.Logger) func(context.Context) error {
	return func(ctx context.Context) error {
		for _, step := range []schemaStep{
			{"conversation_schema_failed", r.conversations.EnsureSchema},
			{"whatsapp_account_schema_failed", r.whatsAppAccounts.EnsureSchema},
		} {
			if err := step.schema(ctx); err != nil {
				log.Error(step.event, "error", err.Error())
				return err
			}
		}
		for _, step := range []schemaStep{
			{"push_devices_schema_failed", r.pushDevices.EnsureSchema},
			{"delivery_log_schema_failed", r.deliveryLog.EnsureSchema},
			{"notification_preferences_schema_failed", r.preferences.EnsureSchema},
			{"campaign_schema_failed", r.campaigns.EnsureSchema},
			{"campaign_suppression_schema_failed", r.suppression.EnsureSchema},
			{"sms_template_schema_failed", r.smsTemplates.EnsureSchema},
			{"voice_schema_failed", r.voice.EnsureSchema},
		} {
			if err := step.schema(ctx); err != nil {
				log.Error(step.event, "error", err)
			}
		}
		if err := r.instructionOutcomes.EnsureSchema(ctx); err != nil {
			log.Error("instruction_outcome_schema_failed", "error", err)
			r.instructionOutcomes = nil
		}
		if r.deadLetters != nil {
			if err := r.deadLetters.EnsureSchema(ctx); err != nil {
				log.Error("dead_letter_schema_failed", "error", err)
				r.deadLetters = nil
			}
		}
		return nil
	}
}

func prepareSchema(ctx context.Context, cfg config.Config, db *sql.DB, repos *repositories, log *slog.Logger) error {
	ensureSchema := repos.ensureSchema(log)
	if !cfg.MigrateOnStart {
		log.Warn("migrations_disabled", "setting", "DB_MIGRATE_ON_START", "race_protection", "off")
		return ensureSchema(ctx)
	}
	// Migrations run under the advisory lock so replicas starting together never apply DDL concurrently.
	if err := migrate.UpWithCallback(ctx, db, "notification", migrations.Notification(), migrate.Options{
		LockID:      migrate.LockIDSharedPostgres,
		LockTimeout: cfg.MigrateLockTimeout,
		Logger:      log,
	}, ensureSchema); err != nil {
		log.Error("notification_migrations_failed", "error", err.Error())
		return err
	}
	return nil
}
