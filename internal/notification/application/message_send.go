package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

type SendMessageCommand struct {
	TenantID         string
	Channel          string
	Recipient        string
	Content          string
	NotificationType string
	MessageID        string
	SystemManaged    bool
	ContentType      string
	OTP              string
	UsageTenantID    string
	SubjectType      string
	SubjectID        string
	WithholdBody     bool
	Attachments      []domain.Attachment
	// shortcut: an outbox retry resends the caption as plain text, store the link if retries must keep the photo.
	ImageLink string
}

type SendMessageUseCase struct {
	repository     OutboxRepository
	provider       MessageProvider
	eventPublisher DeliveryEventPublisher
	deliveryLog    DeliveryLogRepository
	usageCharger   UsageCharger
	clock          Clock
	idGenerator    IDGenerator
	defaultTenant  string
	emailDedupe    *EmailDeduper
}

func NewSendMessageUseCase(
	repository OutboxRepository,
	provider MessageProvider,
	eventPublisher DeliveryEventPublisher,
	deliveryLog DeliveryLogRepository,
	usageCharger UsageCharger,
	clock Clock,
	idGenerator IDGenerator,
	defaultTenant string,
) *SendMessageUseCase {
	return &SendMessageUseCase{
		repository:     repository,
		provider:       provider,
		eventPublisher: eventPublisher,
		deliveryLog:    deliveryLog,
		usageCharger:   usageCharger,
		clock:          clock,
		idGenerator:    idGenerator,
		defaultTenant:  defaultTenant,
	}
}

func (u *SendMessageUseCase) WithEmailDedupe(deduper *EmailDeduper) *SendMessageUseCase {
	u.emailDedupe = deduper
	return u
}

func (u *SendMessageUseCase) Execute(ctx context.Context, command SendMessageCommand) (domain.OutboxMessage, error) {
	tenantID := command.TenantID
	if tenantID == "" {
		tenantID = u.defaultTenant
	}

	channel := command.Channel
	if channel == "" {
		channel = "whatsapp"
	}

	messageID := command.MessageID
	if messageID == "" {
		messageID = u.idGenerator.New("msg")
	} else if existing, ok := u.repository.FindByTenantAndID(tenantID, messageID); ok && alreadySent(existing.Status) {
		return existing, nil
	}

	if err := domain.ValidateAttachments(command.Attachments); err != nil {
		return domain.OutboxMessage{}, err
	}

	providerSent := false
	if strings.EqualFold(channel, "email") {
		send, release := u.emailDedupe.claimContent(ctx, command.NotificationType, command.Recipient, command.Content, command.Attachments)
		if !send {
			return domain.OutboxMessage{ID: messageID, TenantID: tenantID, Channel: channel, Recipient: command.Recipient, Status: domain.StatusSent}, nil
		}
		defer func() {
			if !providerSent {
				release()
			}
		}()
	}

	storedContent := domain.MaskOTP(command.Content, command.OTP)
	if command.WithholdBody {
		storedContent = domain.WithholdBody(command.Content)
	}
	now := u.clock.Now()
	message, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:          messageID,
		TenantID:    tenantID,
		Channel:     channel,
		Recipient:   command.Recipient,
		Content:     storedContent,
		Status:      domain.StatusQueued,
		Retries:     0,
		CreatedAt:   now,
		UpdatedAt:   now,
		ContentType: domain.NormalizeContentType(command.ContentType),
		Masked:      storedContent != command.Content || len(command.Attachments) > 0,
	})
	if err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("build outbox message: %w", err)
	}

	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save queued outbox message: %w", err)
	}

	// Charge before the provider call: a prepaid wallet must be able to refuse.
	if err := u.chargeForSend(ctx, message, command.SystemManaged); err != nil {
		err = fmt.Errorf("usage charge failed: %w", err)
		message = message.MarkFailed(u.clock.Now())
		if saveErr := u.repository.Save(message); saveErr != nil {
			return domain.OutboxMessage{}, fmt.Errorf("save refused outbox message: %w", saveErr)
		}
		u.recordDelivery(ctx, message, command.NotificationType, domain.MessageSendResult{}, err)
		return message, err
	}

	providerCtx := domain.WithImageLink(domain.WithAttachments(domain.WithContentType(ctx, message.ContentType), command.Attachments), command.ImageLink)
	providerCtx = domain.WithMessageUsage(providerCtx, domain.MessageUsage{
		Purpose:     smsPurpose(command.NotificationType),
		TenantID:    usageTenant(message.TenantID, command.UsageTenantID),
		SubjectType: strings.TrimSpace(command.SubjectType),
		SubjectID:   strings.TrimSpace(command.SubjectID),
		MessageID:   message.ID,
	})
	sent, sendErr := sendViaProvider(providerCtx, u.provider, message.TenantID, message.Channel, message.Recipient, strings.TrimSpace(command.Content))
	providerSent = sendErr == nil
	if sendErr != nil {
		message = message.MarkFailed(u.clock.Now())
	} else {
		message = message.MarkSent(sent.Status, sent.ProviderMessageID, u.clock.Now())
	}

	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save delivered outbox message: %w", err)
	}

	u.recordDelivery(ctx, message, command.NotificationType, sent, sendErr)

	warnOnError("delivery_event_publish_failed", u.publishDeliveryEvent(ctx, message, sendErr))

	return message, sendErr
}

func alreadySent(status string) bool {
	return status == domain.StatusSent || status == domain.StatusDelivered
}

func (u *SendMessageUseCase) chargeForSend(ctx context.Context, message domain.OutboxMessage, systemManaged bool) error {
	if systemManaged {
		return nil
	}
	return chargeOutboxMessage(ctx, u.usageCharger, message)
}

func chargeOutboxMessage(ctx context.Context, charger UsageCharger, message domain.OutboxMessage) error {
	if charger == nil || !IsBillable(message.Channel) || message.TenantID == identity.SystemTenantID || isSystemManagedMessage(message.ID) {
		return nil
	}

	return charger.Charge(ctx, UsageCharge{
		TenantID:  message.TenantID,
		Channel:   message.Channel,
		Quantity:  1,
		Reason:    message.Channel + " message to " + message.Recipient,
		Reference: message.ID,
	})
}

func (u *SendMessageUseCase) recordDelivery(
	ctx context.Context,
	message domain.OutboxMessage,
	notificationType string,
	sent domain.MessageSendResult,
	sendErr error,
) {
	appendDeliveryLog(ctx, u.deliveryLog, message, notificationType, message.Content, sent, sendErr)
}

func smsPurpose(notificationType string) string {
	if purpose := strings.TrimSpace(notificationType); purpose != "" {
		return purpose
	}
	return domain.NotificationTypeGeneric
}

func usageTenant(tenantID, override string) string {
	if override = strings.TrimSpace(override); override != "" {
		return override
	}
	if tenantID == identity.SystemTenantID {
		return ""
	}
	return tenantID
}

func appendDeliveryLog(
	ctx context.Context,
	deliveryLog DeliveryLogRepository,
	message domain.OutboxMessage,
	notificationType, content string,
	sent domain.MessageSendResult,
	sendErr error,
) {
	if deliveryLog == nil {
		return
	}
	network := ""
	if strings.EqualFold(message.Channel, "sms") {
		network = domain.RecipientNetwork(message.Recipient)
	}

	subject, body := splitSubjectAndBody(content)
	failureReason := ""
	if sendErr != nil {
		failureReason = sendErr.Error()
	}

	entry, err := domain.NewDeliveryLogEntry(domain.DeliveryLogEntry{
		ID:                 message.ID,
		TenantID:           message.TenantID,
		NotificationType:   notificationType,
		Channel:            message.Channel,
		Recipient:          message.Recipient,
		Subject:            subject,
		Content:            body,
		Status:             message.Status,
		ProviderMessageID:  message.ProviderMessageID,
		FailureReason:      failureReason,
		Purpose:            smsPurpose(notificationType),
		Parts:              sent.Parts,
		RecipientNetwork:   network,
		ProviderResponseID: sent.ProviderResponseID,
		CreatedAt:          message.CreatedAt,
		UpdatedAt:          message.UpdatedAt,
	})
	if err != nil {
		warnOnError("delivery_log_entry_invalid", err, "message_id", message.ID)
		return
	}
	warnOnError("delivery_log_append_failed", deliveryLog.Append(ctx, entry), "message_id", message.ID)
}

func splitSubjectAndBody(content string) (string, string) {
	normalized := strings.ReplaceAll(strings.TrimSpace(content), "\r\n", "\n")
	subject, body, found := strings.Cut(normalized, "\n\n")
	if found && strings.TrimSpace(subject) != "" && !strings.Contains(subject, "\n") {
		return strings.TrimSpace(subject), strings.TrimSpace(body)
	}
	return "", normalized
}

func (u *SendMessageUseCase) publishDeliveryEvent(
	ctx context.Context,
	message domain.OutboxMessage,
	sendErr error,
) error {
	event, err := domain.NewMessageDeliveryUpdated(domain.MessageDeliveryUpdated{
		EventID:    u.idGenerator.New("evt"),
		OccurredAt: u.clock.Now(),
		TenantID:   message.TenantID,
		MessageID:  message.ID,
		Channel:    message.Channel,
		Status:     message.Status,
	})
	if err != nil {
		return err
	}
	if sendErr != nil {
		event.ErrorText = sendErr.Error()
	}

	return u.eventPublisher.PublishDeliveryUpdated(ctx, event)
}
