package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/identity"
)

type SendMessageCommand struct {
	TenantID  string
	Channel   string
	Recipient string
	Content   string
	// NotificationType groups this send in the delivery log. Empty means generic.
	NotificationType string
	// MessageID makes the message id, and so the charge reference, stable
	// across redeliveries. Empty means a fresh id.
	MessageID string
	// SystemManaged marks a text the platform sends on its own (alerts, sign-in
	// codes, account notices). The tenant never pays for those.
	SystemManaged bool
	// ContentType is "" or "text" for plain text, "html" for an HTML email.
	ContentType string
	// OTP is a one-time code inside Content. The provider gets the real text;
	// the outbox and delivery log get it masked.
	OTP string
	// WithholdBody stores only the subject line: the body may carry a link
	// that signs the reader in or resets a password.
	WithholdBody bool
	// Attachments go to the provider only; the outbox and delivery log never hold them.
	Attachments []domain.Attachment
	// ImageLink sends a WhatsApp message as this image, captioned with Content.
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
		// A redelivery after a send whose ack was lost: the recipient already
		// has it.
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
		// A retry could not resend the attachments, so it is refused like a withheld body.
		Masked: storedContent != command.Content || len(command.Attachments) > 0,
	})
	if err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("build outbox message: %w", err)
	}

	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save queued outbox message: %w", err)
	}

	// Charged before the provider is called, never after. A prepaid wallet has
	// to be able to refuse, and once the provider has accepted the message the
	// money is spent whatever the balance says.
	if err := u.chargeForSend(ctx, message, command.SystemManaged); err != nil {
		err = fmt.Errorf("usage charge failed: %w", err)
		message = message.MarkFailed(u.clock.Now())
		if saveErr := u.repository.Save(message); saveErr != nil {
			return domain.OutboxMessage{}, fmt.Errorf("save refused outbox message: %w", saveErr)
		}
		u.recordDelivery(ctx, message, command.NotificationType, err)
		return message, err
	}

	providerCtx := domain.WithImageLink(domain.WithAttachments(domain.WithContentType(ctx, message.ContentType), command.Attachments), command.ImageLink)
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

	u.recordDelivery(ctx, message, command.NotificationType, sendErr)

	if publishErr := u.publishDeliveryEvent(ctx, message, sendErr); publishErr != nil {
		// Transport event failures are not terminal for the message command.
	}

	return message, sendErr
}

func alreadySent(status string) bool {
	return status == domain.StatusSent || status == domain.StatusDelivered
}

// chargeForSend debits the tenant's wallet for one message.
//
// A channel with no rate is not charged rather than being refused: email rides
// on the tenant's own mail server and costs the platform nothing. A missing
// charger means charging is not configured in this deployment, which must not
// silently stop every send. The system tenant is the platform itself, so its
// sends are logged but never debited.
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
		TenantID: message.TenantID,
		Channel:  message.Channel,
		Quantity: 1,
		Reason:   message.Channel + " message to " + message.Recipient,
		// The message id, so a retry of the same message charges once.
		Reference: message.ID,
	})
}

// recordDelivery keeps the message as it was sent, so the log answers what the
// recipient read rather than what a template says now. A logging failure does
// not fail the send: the message already left.
func (u *SendMessageUseCase) recordDelivery(
	ctx context.Context,
	message domain.OutboxMessage,
	notificationType string,
	sendErr error,
) {
	appendDeliveryLog(ctx, u.deliveryLog, message, notificationType, message.Content, sendErr)
}

func appendDeliveryLog(
	ctx context.Context,
	deliveryLog DeliveryLogRepository,
	message domain.OutboxMessage,
	notificationType, content string,
	sendErr error,
) {
	if deliveryLog == nil {
		return
	}

	subject, body := splitSubjectAndBody(content)
	failureReason := ""
	if sendErr != nil {
		failureReason = sendErr.Error()
	}

	entry, err := domain.NewDeliveryLogEntry(domain.DeliveryLogEntry{
		ID:                message.ID,
		TenantID:          message.TenantID,
		NotificationType:  notificationType,
		Channel:           message.Channel,
		Recipient:         message.Recipient,
		Subject:           subject,
		Content:           body,
		Status:            message.Status,
		ProviderMessageID: message.ProviderMessageID,
		FailureReason:     failureReason,
		CreatedAt:         message.CreatedAt,
		UpdatedAt:         message.UpdatedAt,
	})
	if err != nil {
		return
	}
	_ = deliveryLog.Append(ctx, entry)
}

// splitSubjectAndBody mirrors how the email provider reads content: a subject
// on the first line, then a blank line, then the body.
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
