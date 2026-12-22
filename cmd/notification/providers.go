package main

import (
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/infrastructure"
	"github.com/truckmoov/services-go/pkg/config"
	redisstore "github.com/truckmoov/services-go/pkg/redis"
)

type providers struct {
	accountCipher application.WhatsAppTokenCipher
	signup        *infrastructure.MetaWhatsAppEmbeddedSignupProvider
	whatsApp      *infrastructure.MetaWhatsAppMessageProvider
	push          *infrastructure.FCMPushProvider
	message       *infrastructure.MultiChannelMessageProvider
	sms           *infrastructure.DotgoSMSMessageProvider
	email         *infrastructure.SMTPEmailMessageProvider
	template      *infrastructure.MetaWhatsAppTemplateProvider
}

func newAccountCipher(cfg config.Config, log *slog.Logger) (application.WhatsAppTokenCipher, error) {
	if strings.TrimSpace(cfg.WhatsAppAccountEncryptionKey) == "" {
		if cfg.IsProduction() {
			log.Error("whatsapp_account_cipher_unconfigured", "message", "WHATSAPP_ACCOUNT_ENCRYPTION_KEY is required in production: connected WhatsApp accounts cannot store their tokens without it")
			return nil, errCipherRequired
		}
		log.Warn("whatsapp_account_cipher_unconfigured", "message", "set WHATSAPP_ACCOUNT_ENCRYPTION_KEY to enable connected WhatsApp accounts")
		return nil, nil
	}
	tokenCipher, err := infrastructure.NewAESTokenCipher(cfg.WhatsAppAccountEncryptionKey)
	if err != nil {
		log.Error("whatsapp_account_cipher_invalid", "error", err.Error())
		return nil, err
	}
	return tokenCipher, nil
}

func newProviders(cfg config.Config, log *slog.Logger, repos *repositories, redisClient *redisstore.Store) (*providers, error) {
	accountCipher, err := newAccountCipher(cfg, log)
	if err != nil {
		return nil, err
	}

	signup := infrastructure.NewMetaWhatsAppEmbeddedSignupProvider(cfg.WhatsAppAPIBaseURL, cfg.WhatsAppAppID, cfg.WhatsAppAppSecret)
	if strings.TrimSpace(cfg.WhatsAppAppID) == "" || strings.TrimSpace(cfg.WhatsAppAppSecret) == "" {
		log.Warn("whatsapp_embedded_signup_unconfigured", "message", "set WHATSAPP_APP_ID and WHATSAPP_APP_SECRET to enable embedded signup")
	}

	whatsApp := infrastructure.NewMetaWhatsAppMessageProvider(cfg.WhatsAppAPIBaseURL, repos.whatsAppAccounts, accountCipher, cfg.WhatsAppPhoneNumberID, cfg.WhatsAppAccessToken)
	sms := infrastructure.NewDotgoSMSMessageProvider(infrastructure.DotgoSMSConfig{
		BaseURL:       cfg.DotgoBaseURL,
		AccountID:     cfg.DotgoTransactionalAccountID,
		APIToken:      cfg.DotgoTransactionalAPIToken,
		SenderMask:    cfg.DotgoTransactionalSenderMask,
		CallbackURL:   cfg.DotgoCallbackURL,
		WebhookSecret: cfg.DotgoWebhookSecret,
	}, nil)
	email := infrastructure.NewSMTPEmailMessageProvider(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPFromAddress, cfg.SMTPFromName)
	if strings.TrimSpace(cfg.SMTPHost) == "" || strings.TrimSpace(cfg.SMTPFromAddress) == "" {
		log.Warn("email_provider_unconfigured", "message", "set SMTP_HOST, SMTP_PORT, and SMTP_FROM_ADDRESS before enabling email delivery")
	}
	push, err := infrastructure.NewFCMPushProvider("", cfg.FCMProjectID, cfg.FCMServiceAccountJSON, repos.pushDevices, infrastructure.NewRedisEventClaims(redisClient), nil)
	if err != nil {
		log.Error("push_provider_invalid", "error", err.Error())
	}
	if push == nil {
		log.Warn("push_provider_unconfigured", "message", "set FCM_PROJECT_ID and FCM_SERVICE_ACCOUNT_JSON to enable push notifications")
	}
	template := infrastructure.NewMetaWhatsAppTemplateProvider(cfg.WhatsAppAPIBaseURL, repos.whatsAppAccounts, accountCipher, cfg.WhatsAppBusinessAccountID, cfg.WhatsAppAccessToken)
	if cfg.DotgoWebhookSecret == "" {
		log.Warn("sms_receipts_unconfigured", "message", "set DOTGO_WEBHOOK_SECRET to validate Dotgo delivery receipts; auth must also set DOTGO_CALLBACK_URL to this service's /notify/sms/webhook")
	}

	return &providers{
		accountCipher: accountCipher,
		signup:        signup,
		whatsApp:      whatsApp,
		push:          push,
		message:       infrastructure.NewMultiChannelMessageProvider(whatsApp, sms, email).WithPush(push),
		sms:           sms,
		email:         email,
		template:      template,
	}, nil
}
