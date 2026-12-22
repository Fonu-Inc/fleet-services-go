package application

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type JobInstructionHeaderMedia struct {
	Type     string
	Link     string
	ID       string
	Filename string
}

type JobInstructionButtonParameter struct {
	Index   int
	Type    string
	Text    string
	Payload string
}

type SendJobInstructionCommand struct {
	TenantID              string
	JobID                 string
	DriverID              string
	Recipient             string
	TemplateName          string
	Language              string
	DriverName            string
	JobReference          string
	PickupLocation        string
	DeliveryLocation      string
	CargoDescription      string
	Priority              string
	HeaderMedia           *JobInstructionHeaderMedia
	ButtonParameters      []JobInstructionButtonParameter
	BeforeSend            func(ctx context.Context) error
	MessageID             string
	ConversationMessageID string
}

type SendJobInstructionUseCase struct {
	repository             OutboxRepository
	conversationRepository WhatsAppConversationRepository
	templateProvider       WhatsAppTemplateProvider
	messageProvider        WhatsAppTemplateMessageProvider
	eventPublisher         DeliveryEventPublisher
	deliveryLog            DeliveryLogRepository
	clock                  Clock
	idGenerator            IDGenerator
	defaultTenant          string
	charger                UsageCharger
}

var (
	ErrJobInstructionRecipientRequired          = errors.New("recipient is required")
	ErrJobInstructionTemplateNameRequired       = errors.New("template name is required")
	ErrJobInstructionTemplateNotFound           = errors.New("job assignment template not found")
	ErrJobInstructionTemplateNotApproved        = errors.New("job assignment template must be approved before sending")
	ErrJobInstructionTemplateNotCompatible      = errors.New("template is not a valid job assignment template")
	ErrJobInstructionDriverNameRequired         = errors.New("driver name is required")
	ErrJobInstructionReferenceRequired          = errors.New("job reference is required")
	ErrJobInstructionPickupLocationRequired     = errors.New("pickup location is required")
	ErrJobInstructionDeliveryLocationRequired   = errors.New("delivery location is required")
	ErrJobInstructionCargoDescriptionRequired   = errors.New("cargo description is required")
	ErrJobInstructionPriorityRequired           = errors.New("priority is required")
	ErrJobInstructionHeaderMediaRequired        = errors.New("header media is required for this template")
	ErrJobInstructionHeaderMediaTypeMismatch    = errors.New("header media type does not match the template header format")
	ErrJobInstructionHeaderMediaValueRequired   = errors.New("header media requires either a link or id")
	ErrJobInstructionButtonParameterRequired    = errors.New("button parameter is required for this template")
	ErrJobInstructionButtonParameterValueNeeded = errors.New("button parameter value is required for this template")
)

func NewSendJobInstructionUseCase(repository OutboxRepository, conversationRepository WhatsAppConversationRepository, templateProvider WhatsAppTemplateProvider, messageProvider WhatsAppTemplateMessageProvider, eventPublisher DeliveryEventPublisher, clock Clock, idGenerator IDGenerator, defaultTenant string) *SendJobInstructionUseCase {
	return &SendJobInstructionUseCase{repository: repository, conversationRepository: conversationRepository, templateProvider: templateProvider, messageProvider: messageProvider, eventPublisher: eventPublisher, clock: clock, idGenerator: idGenerator, defaultTenant: defaultTenant}
}

func (u *SendJobInstructionUseCase) WithDeliveryLog(deliveryLog DeliveryLogRepository) *SendJobInstructionUseCase {
	u.deliveryLog = deliveryLog
	return u
}

func (u *SendJobInstructionUseCase) WithCharger(charger UsageCharger) *SendJobInstructionUseCase {
	u.charger = charger
	return u
}

type ConversationRecordError struct{ Err error }

func (e *ConversationRecordError) Error() string {
	return "record job instruction in conversation: " + e.Err.Error()
}

func (e *ConversationRecordError) Unwrap() error { return e.Err }

type preparedJobInstruction struct {
	template   domain.WhatsAppTemplate
	language   string
	components []map[string]any
}

func (u *SendJobInstructionUseCase) Execute(ctx context.Context, command SendJobInstructionCommand) (domain.OutboxMessage, error) {
	tenantID, err := resolveNotificationTenant(command.TenantID, u.defaultTenant)
	if err != nil {
		return domain.OutboxMessage{}, err
	}
	if strings.TrimSpace(command.Recipient) == "" {
		return domain.OutboxMessage{}, ErrJobInstructionRecipientRequired
	}
	if strings.TrimSpace(command.TemplateName) == "" {
		return domain.OutboxMessage{}, ErrJobInstructionTemplateNameRequired
	}

	prepared, err := u.prepare(ctx, tenantID, command)
	if err != nil {
		return u.refuse(ctx, tenantID, command, err)
	}
	if existing, sent := u.alreadySent(tenantID, command); sent {
		if err := u.recordConversation(ctx, tenantID, command, prepared, existing.Status, existing.ProviderMessageID); err != nil {
			return existing, &ConversationRecordError{Err: err}
		}
		return existing, nil
	}

	message, err := u.queue(tenantID, command, prepared)
	if err != nil {
		return domain.OutboxMessage{}, err
	}
	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save queued outbox message: %w", err)
	}

	if err := u.beforeSend(ctx, command, message); err != nil {
		message = message.MarkFailed(u.clock.Now())
		if saveErr := u.repository.Save(message); saveErr != nil {
			return domain.OutboxMessage{}, fmt.Errorf("save refused outbox message: %w", saveErr)
		}
		u.logDelivery(ctx, message, command, prepared.template.Name, err)
		return message, err
	}

	usageCtx := domain.WithMessageUsage(ctx, domain.MessageUsage{
		Purpose: domain.NotificationTypeJobAssignment, TenantID: usageTenant(tenantID, ""), SubjectType: "job", SubjectID: strings.TrimSpace(command.JobID), MessageID: message.ID,
	})
	result, sendErr := u.messageProvider.SendTemplate(usageCtx, domain.WhatsAppTemplateMessageRequest{
		TenantID:   tenantID,
		Recipient:  strings.TrimSpace(command.Recipient),
		Name:       prepared.template.Name,
		Language:   prepared.language,
		Components: prepared.components,
	})
	if sendErr != nil {
		message = message.MarkFailed(u.clock.Now())
	} else {
		message = message.MarkSent(result.Status, result.MessageID, u.clock.Now())
	}

	if err := u.repository.Save(message); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save delivered outbox message: %w", err)
	}
	u.logDelivery(ctx, message, command, prepared.template.Name, sendErr)

	warnOnError("delivery_event_publish_failed", publishNotificationDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, u.clock, message, sendErr))
	if sendErr != nil {
		return message, sendErr
	}

	if err := u.recordConversation(ctx, tenantID, command, prepared, result.Status, result.MessageID); err != nil {
		return message, &ConversationRecordError{Err: err}
	}
	return message, nil
}

func (u *SendJobInstructionUseCase) prepare(ctx context.Context, tenantID string, command SendJobInstructionCommand) (preparedJobInstruction, error) {
	template, err := u.findTemplateByName(ctx, tenantID, strings.TrimSpace(command.TemplateName))
	if err != nil {
		return preparedJobInstruction{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(template.Status), "APPROVED") {
		return preparedJobInstruction{}, ErrJobInstructionTemplateNotApproved
	}
	if !hasMinimumJobAssignmentPlaceholders(template.Components) {
		return preparedJobInstruction{}, ErrJobInstructionTemplateNotCompatible
	}
	components, err := buildJobInstructionSendComponents(template, command)
	if err != nil {
		return preparedJobInstruction{}, err
	}
	language := strings.TrimSpace(command.Language)
	if language == "" {
		language = strings.TrimSpace(template.Language)
	}
	if language == "" {
		language = "en_US"
	}
	return preparedJobInstruction{template: template, language: language, components: components}, nil
}

func (u *SendJobInstructionUseCase) refuse(ctx context.Context, tenantID string, command SendJobInstructionCommand, cause error) (domain.OutboxMessage, error) {
	now := u.clock.Now()
	message, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:        u.messageID(command),
		TenantID:  tenantID,
		Channel:   "whatsapp",
		Recipient: normalizeConversationPhone(command.Recipient),
		Content:   buildJobInstructionContent(command, strings.TrimSpace(command.TemplateName), strings.TrimSpace(command.Language)),
		Status:    domain.StatusFailed,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err == nil {
		u.logDelivery(ctx, message, command, strings.TrimSpace(command.TemplateName), cause)
	}
	return domain.OutboxMessage{}, cause
}

func (u *SendJobInstructionUseCase) messageID(command SendJobInstructionCommand) string {
	if id := strings.TrimSpace(command.MessageID); id != "" {
		return id
	}
	return u.idGenerator.New("msg")
}

func (u *SendJobInstructionUseCase) queue(tenantID string, command SendJobInstructionCommand, prepared preparedJobInstruction) (domain.OutboxMessage, error) {
	now := u.clock.Now()
	message, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:        u.messageID(command),
		TenantID:  tenantID,
		Channel:   "whatsapp",
		Recipient: normalizeConversationPhone(command.Recipient),
		Content:   buildJobInstructionContent(command, prepared.template.Name, prepared.language),
		Status:    domain.StatusQueued,
		Retries:   0,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("build outbox message: %w", err)
	}
	return message, nil
}

func (u *SendJobInstructionUseCase) alreadySent(tenantID string, command SendJobInstructionCommand) (domain.OutboxMessage, bool) {
	id := strings.TrimSpace(command.MessageID)
	if id == "" {
		return domain.OutboxMessage{}, false
	}
	message, found := u.repository.FindByTenantAndID(tenantID, id)
	return message, found && message.ProviderMessageID != ""
}

func (u *SendJobInstructionUseCase) beforeSend(ctx context.Context, command SendJobInstructionCommand, message domain.OutboxMessage) error {
	if command.BeforeSend != nil {
		return command.BeforeSend(ctx)
	}
	if err := chargeOutboxMessage(ctx, u.charger, message); err != nil {
		return fmt.Errorf("usage charge failed: %w", err)
	}
	return nil
}

func (u *SendJobInstructionUseCase) logDelivery(ctx context.Context, message domain.OutboxMessage, command SendJobInstructionCommand, templateName string, sendErr error) {
	appendDeliveryLog(ctx, u.deliveryLog, message, domain.NotificationTypeJobAssignment, jobInstructionLogContent(command, templateName), domain.MessageSendResult{}, sendErr)
}

func jobInstructionLogContent(command SendJobInstructionCommand, templateName string) string {
	return fmt.Sprintf("Job %s from %s to %s sent as template %s", strings.TrimSpace(command.JobReference), strings.TrimSpace(command.PickupLocation), strings.TrimSpace(command.DeliveryLocation), templateName)
}

func (u *SendJobInstructionUseCase) recordConversation(ctx context.Context, tenantID string, command SendJobInstructionCommand, prepared preparedJobInstruction, status, providerMessageID string) error {
	template := prepared.template
	_, _, err := recordOutboundConversationMessage(ctx, u.conversationRepository, u.clock, u.idGenerator, outboundConversationMessageParams{
		MessageID:         command.ConversationMessageID,
		TenantID:          tenantID,
		Recipient:         command.Recipient,
		DriverName:        command.DriverName,
		MessageType:       "template",
		Text:              buildConversationPreview("template", "", template.Name, ""),
		TemplateName:      template.Name,
		ProviderMessageID: providerMessageID,
		Status:            status,
		Payload: map[string]any{
			"kind":              "job_instruction",
			"type":              "template",
			"job_id":            strings.TrimSpace(command.JobID),
			"driver_id":         strings.TrimSpace(command.DriverID),
			"template_name":     template.Name,
			"language":          prepared.language,
			"driver_name":       strings.TrimSpace(command.DriverName),
			"job_reference":     strings.TrimSpace(command.JobReference),
			"pickup_location":   strings.TrimSpace(command.PickupLocation),
			"delivery_location": strings.TrimSpace(command.DeliveryLocation),
			"cargo_description": strings.TrimSpace(command.CargoDescription),
			"priority":          strings.TrimSpace(command.Priority),
		},
		SentTemplate: true,
	})
	return err
}

func (u *SendJobInstructionUseCase) findTemplateByName(ctx context.Context, tenantID, templateName string) (domain.WhatsAppTemplate, error) {
	return findWhatsAppTemplateByName(ctx, u.templateProvider, tenantID, templateName)
}
