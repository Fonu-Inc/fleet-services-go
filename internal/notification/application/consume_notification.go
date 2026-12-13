package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/eventbus"
)

// ConsumeNotificationUseCase handles tm.*.notification.send events from the bus.
type ConsumeNotificationUseCase struct {
	send          *SendMessageUseCase
	signingSecret string
	log           *slog.Logger
}

func NewConsumeNotificationUseCase(send *SendMessageUseCase, signingSecret string, log *slog.Logger) *ConsumeNotificationUseCase {
	return &ConsumeNotificationUseCase{send: send, signingSecret: signingSecret, log: log}
}

func (u *ConsumeNotificationUseCase) Handle(ctx context.Context, envelope eventbus.EventEnvelope) (err error) {
	if err := verifyNotification(u.signingSecret, envelope); err != nil {
		u.log.Error("notification_send_rejected", "tenant", envelope.TenantID, "subject", envelope.Subject, "event", envelope.ID, "error", err)
		return nil
	}

	recipient, _ := envelope.Data["recipient"].(string)
	content, _ := envelope.Data["content"].(string)
	channel, _ := envelope.Data["channel"].(string)
	notificationType, _ := envelope.Data["notification_type"].(string)
	contentType, _ := envelope.Data["content_type"].(string)
	withholdBody, _ := envelope.Data["withhold_body"].(bool)
	imageLink, _ := envelope.Data["image_url"].(string)
	if imageLink != "" && !strings.HasPrefix(imageLink, "https://") {
		u.log.Warn("notification_send_image_dropped", "tenant", envelope.TenantID, "event", envelope.ID)
		imageLink = ""
	}

	if recipient == "" || content == "" {
		u.log.Warn("notification_send_invalid", "tenant", envelope.TenantID)
		return nil
	}

	if channel == "" {
		channel = "whatsapp"
	}

	attachments, err := domain.ParseAttachments(envelope.Data["attachments"])
	if err == nil && len(attachments) > 0 && channel != "email" {
		err = errors.New("attachments are only supported on email")
	}
	if err != nil {
		u.log.Error("notification_send_invalid_attachments", "tenant", envelope.TenantID, "event", envelope.ID, "error", err)
		return nil
	}

	if channel == "email" {
		dedupeKey, _ := envelope.Data["dedupe_key"].(string)
		var releases []func()
		for _, claim := range []struct{ key, reason string }{{envelope.ID, "event"}, {dedupeKey, "key"}} {
			send, release := u.send.emailDedupe.claimEvent(ctx, claim.key, claim.reason, notificationType, recipient)
			if !send {
				for _, r := range releases {
					r()
				}
				return nil
			}
			releases = append(releases, release)
		}
		defer func() {
			if err != nil {
				for _, r := range releases {
					r()
				}
			}
		}()
	}

	_, err = u.send.Execute(ctx, SendMessageCommand{
		TenantID:         envelope.TenantID,
		Channel:          channel,
		Recipient:        recipient,
		Content:          content,
		NotificationType: notificationType,
		ContentType:      contentType,
		WithholdBody:     withholdBody,
		Attachments:      attachments,
		ImageLink:        imageLink,
		MessageID:        systemMessageID(envelope.ID),
		SystemManaged:    true,
	})
	if isTerminalChargeRefusal(err) {
		u.log.Warn("notification_charge_refused", "tenant", envelope.TenantID, "event", envelope.ID, "error", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("send notification to %s: %w", recipient, err)
	}
	return nil
}

// systemMessageID keeps redeliveries on one id and marks the notice as system-managed, so a retry is free too.
func systemMessageID(envelopeID string) string {
	if envelopeID == "" {
		return ""
	}
	return systemMessagePrefix + envelopeID
}

func stableMessageID(envelopeID string) string {
	if envelopeID == "" {
		return ""
	}
	return "msg-" + envelopeID
}

func stableConversationMessageID(envelopeID string) string {
	if envelopeID == "" {
		return ""
	}
	return "wam-" + envelopeID
}

// A refused charge never succeeds on redelivery, and the message is already
// recorded as failed, so it is acked rather than looped.
func isTerminalChargeRefusal(err error) bool {
	return errors.Is(err, ErrInsufficientFunds) || errors.Is(err, ErrChannelDisabled)
}
