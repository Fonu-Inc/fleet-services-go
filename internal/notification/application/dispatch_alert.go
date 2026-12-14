package application

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
	"github.com/truckmoov/services-go/pkg/identity"
)

type AlertSetting struct {
	AlertType   string
	Enabled     bool
	Channels    []string
	Recipients  []string
	MinSeverity string
}

const InAppChannel = "in_app"

type AdminInboxAlert struct {
	EventID   string
	AlertType string
	Severity  string
	Title     string
	Body      string
}

type AdminInbox interface {
	Record(ctx context.Context, alert AdminInboxAlert) error
}

type AlertSettingsReader interface {
	ForAlertType(ctx context.Context, alertType string) (*AlertSetting, error)
}

var severityRank = map[string]int{"low": 0, "medium": 1, "high": 2, "critical": 3}

const SystemTenantID = identity.SystemTenantID

var knownAlertTypes = map[string]bool{
	"new_tenant_signup":   true,
	"system_errors":       true,
	"billing_alerts":      true,
	"security_alerts":     true,
	"installation_issues": true,
	"device_approvals":    true,
}

func IsKnownAlertType(alertType string) bool {
	return knownAlertTypes[alertType]
}

type DispatchAlertUseCase struct {
	settings AlertSettingsReader
	send     *SendMessageUseCase
	inbox    AdminInbox
	claims   EventClaimStore
	log      *slog.Logger
}

func NewDispatchAlertUseCase(
	settings AlertSettingsReader,
	send *SendMessageUseCase,
	inbox AdminInbox,
	claims EventClaimStore,
	log *slog.Logger,
) *DispatchAlertUseCase {
	return &DispatchAlertUseCase{settings: settings, send: send, inbox: inbox, claims: claims, log: log}
}

func (u *DispatchAlertUseCase) Handle(ctx context.Context, envelope eventbus.EventEnvelope) error {
	alertType, _ := envelope.Data["alert_type"].(string)
	severity, _ := envelope.Data["severity"].(string)
	subject, _ := envelope.Data["subject"].(string)
	body, _ := envelope.Data["body"].(string)

	if envelope.ID == "" {
		u.log.Warn("alert_without_id", "alert_type", alertType)
		return nil
	}

	if subject == "" || !IsKnownAlertType(alertType) {
		u.log.Warn("alert_invalid", "known_type", IsKnownAlertType(alertType))
		return nil
	}

	// The payload tenant is untrusted on a platform subject; trusting it would charge a customer for a platform alert.
	if envelope.TenantID != SystemTenantID {
		u.log.Warn("alert_wrong_tenant", "alert_type", alertType)
		return nil
	}

	setting, err := u.settings.ForAlertType(ctx, alertType)
	if err != nil {
		// Retried: dropping on a config read failure would lose exactly the alerts worth hearing about.
		return fmt.Errorf("read alert settings for %s: %w", alertType, err)
	}

	if reason := suppressionReason(setting, severity); reason != "" {
		u.log.Info("alert_suppressed", "alert_type", alertType, "reason", reason)
		return nil
	}

	content := subject
	if body != "" {
		content = subject + "\n\n" + body
	}

	var failures int
	if hasChannel(setting.Channels, InAppChannel) {
		key := strings.Join([]string{"alert", envelope.ID, InAppChannel}, "|")
		_, inboxErr := sendOnce(ctx, u.claims, key, func() error {
			if u.inbox == nil {
				return fmt.Errorf("admin inbox is not configured")
			}
			return u.inbox.Record(ctx, AdminInboxAlert{
				EventID:   envelope.ID,
				AlertType: alertType,
				Severity:  severity,
				Title:     subject,
				Body:      body,
			})
		})
		if inboxErr != nil {
			failures++
			u.log.Warn("alert_send_failed", "alert_type", alertType, "channel", InAppChannel, "error", inboxErr)
		}
	}

	for _, recipient := range setting.Recipients {
		for _, channel := range setting.Channels {
			if channel == InAppChannel || !reachableOn(channel, recipient) {
				continue
			}
			key := strings.Join([]string{"alert", envelope.ID, recipient, channel}, "|")
			_, sendErr := sendOnce(ctx, u.claims, key, func() error {
				_, err := u.send.Execute(ctx, SendMessageCommand{
					TenantID:         SystemTenantID,
					Channel:          channel,
					Recipient:        recipient,
					Content:          content,
					NotificationType: domain.NotificationTypeGeneric,
				})
				return err
			})
			if sendErr != nil {
				failures++
				u.log.Warn("alert_send_failed",
					"alert_type", alertType, "channel", channel, "error", sendErr)
			}
		}
	}

	if failures > 0 {
		return fmt.Errorf("alert %s: %d delivery attempt(s) failed", alertType, failures)
	}
	return nil
}

func reachableOn(channel, recipient string) bool {
	return (channel == "email") == strings.Contains(recipient, "@")
}

func suppressionReason(setting *AlertSetting, severity string) string {
	if setting == nil {
		return "not_configured"
	}
	if !setting.Enabled {
		return "disabled"
	}
	if len(setting.Channels) == 0 {
		return "no_channels"
	}
	if len(setting.Recipients) == 0 && !hasChannel(setting.Channels, InAppChannel) {
		return "no_recipients"
	}
	if severityRank[severity] < severityRank[setting.MinSeverity] {
		return "below_severity"
	}
	return ""
}
