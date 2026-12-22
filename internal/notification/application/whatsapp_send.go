package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type SendWhatsAppTextMessageCommand struct {
	TenantID  string
	Recipient string
	Message   string
}

type SendWhatsAppMediaMessageCommand struct {
	TenantID  string
	Recipient string
	MediaType string
	MediaID   string
	MediaLink string
	Caption   string
	Filename  string
}

type SendWhatsAppTextMessageUseCase struct {
	repository             OutboxRepository
	conversationRepository WhatsAppConversationRepository
	provider               WhatsAppConversationMessageProvider
	eventPublisher         DeliveryEventPublisher
	clock                  Clock
	idGenerator            IDGenerator
	defaultTenant          string
}

type SendWhatsAppMediaMessageUseCase struct {
	repository             OutboxRepository
	conversationRepository WhatsAppConversationRepository
	provider               WhatsAppConversationMessageProvider
	eventPublisher         DeliveryEventPublisher
	clock                  Clock
	idGenerator            IDGenerator
	defaultTenant          string
}

func NewSendWhatsAppTextMessageUseCase(repository OutboxRepository, conversationRepository WhatsAppConversationRepository, provider WhatsAppConversationMessageProvider, eventPublisher DeliveryEventPublisher, clock Clock, idGenerator IDGenerator, defaultTenant string) *SendWhatsAppTextMessageUseCase {
	return &SendWhatsAppTextMessageUseCase{repository: repository, conversationRepository: conversationRepository, provider: provider, eventPublisher: eventPublisher, clock: clock, idGenerator: idGenerator, defaultTenant: defaultTenant}
}

func NewSendWhatsAppMediaMessageUseCase(repository OutboxRepository, conversationRepository WhatsAppConversationRepository, provider WhatsAppConversationMessageProvider, eventPublisher DeliveryEventPublisher, clock Clock, idGenerator IDGenerator, defaultTenant string) *SendWhatsAppMediaMessageUseCase {
	return &SendWhatsAppMediaMessageUseCase{repository: repository, conversationRepository: conversationRepository, provider: provider, eventPublisher: eventPublisher, clock: clock, idGenerator: idGenerator, defaultTenant: defaultTenant}
}

func (u *SendWhatsAppTextMessageUseCase) Execute(ctx context.Context, command SendWhatsAppTextMessageCommand) (domain.OutboxMessage, domain.WhatsAppConversation, domain.WhatsAppConversationMessage, error) {
	tenantID, err := resolveNotificationTenant(command.TenantID, u.defaultTenant)
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}
	if strings.TrimSpace(command.Recipient) == "" {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrOtherTemplateRecipientRequired
	}
	if strings.TrimSpace(command.Message) == "" {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrWhatsAppMessageRequired
	}

	conversation, err := requireOpenConversation(ctx, u.conversationRepository, tenantID, command.Recipient, u.clock.Now())
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}

	outboxMessage, err := u.queueOutbox(tenantID, command.Recipient, command.Message)
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}
	delivery, err := u.deliver(ctx, tenantID, outboxMessage, command.Recipient, command.Message, "")
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}
	outboxMessage, result, sendErr := delivery.Outbox, delivery.Result, delivery.SendErr
	if sendErr != nil {
		return outboxMessage, conversation, domain.WhatsAppConversationMessage{}, sendErr
	}

	updatedConversation, conversationMessage, err := recordOutboundConversationMessage(ctx, u.conversationRepository, u.clock, u.idGenerator, outboundConversationMessageParams{
		Conversation:      conversation,
		TenantID:          tenantID,
		Recipient:         command.Recipient,
		MessageType:       "text",
		Text:              strings.TrimSpace(command.Message),
		ProviderMessageID: result.MessageID,
		Status:            result.Status,
		Payload: map[string]any{
			"type": "text",
			"body": strings.TrimSpace(command.Message),
		},
	})
	if err != nil {
		return outboxMessage, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}

	return outboxMessage, updatedConversation, conversationMessage, nil
}

func (u *SendWhatsAppTextMessageUseCase) queueOutbox(tenantID, recipient, message string) (domain.OutboxMessage, error) {
	now := u.clock.Now()
	outboxMessage, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:        u.idGenerator.New("msg"),
		TenantID:  tenantID,
		Channel:   "whatsapp",
		Recipient: normalizeConversationPhone(recipient),
		Content:   strings.TrimSpace(message),
		Status:    domain.StatusQueued,
		Retries:   0,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("build outbox message: %w", err)
	}
	if err := u.repository.Save(outboxMessage); err != nil {
		return domain.OutboxMessage{}, fmt.Errorf("save queued outbox message: %w", err)
	}
	return outboxMessage, nil
}

type textDelivery struct {
	Outbox  domain.OutboxMessage
	Result  domain.WhatsAppSendResult
	SendErr error
}

func (u *SendWhatsAppTextMessageUseCase) deliver(ctx context.Context, tenantID string, outboxMessage domain.OutboxMessage, recipient, message, actorID string) (textDelivery, error) {
	usageCtx := domain.WithMessageUsage(ctx, domain.MessageUsage{Purpose: "whatsapp_reply", TenantID: usageTenant(tenantID, ""), MessageID: outboxMessage.ID, ActorID: actorID})
	result, sendErr := u.provider.SendText(usageCtx, tenantID, recipient, message)
	if sendErr != nil {
		outboxMessage = outboxMessage.MarkFailed(u.clock.Now())
	} else {
		outboxMessage = outboxMessage.MarkSent(result.Status, result.MessageID, u.clock.Now())
	}
	if err := u.repository.Save(outboxMessage); err != nil {
		return textDelivery{}, fmt.Errorf("save delivered outbox message: %w", err)
	}
	warnOnError("delivery_event_publish_failed", publishNotificationDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, u.clock, outboxMessage, sendErr))
	return textDelivery{Outbox: outboxMessage, Result: result, SendErr: sendErr}, nil
}

func (u *SendWhatsAppMediaMessageUseCase) Execute(ctx context.Context, command SendWhatsAppMediaMessageCommand) (domain.OutboxMessage, domain.WhatsAppConversation, domain.WhatsAppConversationMessage, error) {
	tenantID, err := resolveNotificationTenant(command.TenantID, u.defaultTenant)
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}
	if strings.TrimSpace(command.Recipient) == "" {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrOtherTemplateRecipientRequired
	}
	mediaType := strings.ToLower(strings.TrimSpace(command.MediaType))
	if mediaType == "" {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrWhatsAppMediaTypeRequired
	}
	if !isSupportedOutboundMediaType(mediaType) {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrWhatsAppMediaTypeUnsupported
	}
	if strings.TrimSpace(command.MediaID) == "" && strings.TrimSpace(command.MediaLink) == "" {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, ErrWhatsAppMediaValueRequired
	}

	conversation, err := requireOpenConversation(ctx, u.conversationRepository, tenantID, command.Recipient, u.clock.Now())
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}

	content := buildMediaOutboxContent(mediaType, command.MediaID, command.MediaLink, command.Caption)
	now := u.clock.Now()
	outboxMessage, err := domain.NewOutboxMessage(domain.OutboxMessage{
		ID:        u.idGenerator.New("msg"),
		TenantID:  tenantID,
		Channel:   "whatsapp",
		Recipient: normalizeConversationPhone(command.Recipient),
		Content:   content,
		Status:    domain.StatusQueued,
		Retries:   0,
		CreatedAt: now,
		UpdatedAt: now,
	})
	if err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, fmt.Errorf("build outbox message: %w", err)
	}
	if err := u.repository.Save(outboxMessage); err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, fmt.Errorf("save queued outbox message: %w", err)
	}

	usageCtx := domain.WithMessageUsage(ctx, domain.MessageUsage{Purpose: "whatsapp_reply", TenantID: usageTenant(tenantID, ""), MessageID: outboxMessage.ID})
	result, sendErr := u.provider.SendMedia(usageCtx, domain.WhatsAppMediaMessageRequest{
		TenantID:  tenantID,
		Recipient: command.Recipient,
		MediaType: mediaType,
		MediaID:   strings.TrimSpace(command.MediaID),
		MediaLink: strings.TrimSpace(command.MediaLink),
		Caption:   strings.TrimSpace(command.Caption),
		Filename:  strings.TrimSpace(command.Filename),
	})
	if sendErr != nil {
		outboxMessage = outboxMessage.MarkFailed(u.clock.Now())
	} else {
		outboxMessage = outboxMessage.MarkSent(result.Status, result.MessageID, u.clock.Now())
	}
	if err := u.repository.Save(outboxMessage); err != nil {
		return domain.OutboxMessage{}, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, fmt.Errorf("save delivered outbox message: %w", err)
	}
	warnOnError("delivery_event_publish_failed", publishNotificationDeliveryEvent(ctx, u.eventPublisher, u.idGenerator, u.clock, outboxMessage, sendErr))
	if sendErr != nil {
		return outboxMessage, conversation, domain.WhatsAppConversationMessage{}, sendErr
	}

	updatedConversation, conversationMessage, err := recordOutboundConversationMessage(ctx, u.conversationRepository, u.clock, u.idGenerator, outboundConversationMessageParams{
		Conversation:      conversation,
		TenantID:          tenantID,
		Recipient:         command.Recipient,
		MessageType:       mediaType,
		ProviderMessageID: result.MessageID,
		Status:            result.Status,
		MediaType:         mediaType,
		MediaID:           strings.TrimSpace(command.MediaID),
		MediaLink:         strings.TrimSpace(command.MediaLink),
		Caption:           strings.TrimSpace(command.Caption),
		Payload: map[string]any{
			"type":       mediaType,
			"media_id":   strings.TrimSpace(command.MediaID),
			"media_link": strings.TrimSpace(command.MediaLink),
			"caption":    strings.TrimSpace(command.Caption),
		},
	})
	if err != nil {
		return outboxMessage, domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}

	return outboxMessage, updatedConversation, conversationMessage, nil
}

type outboundConversationMessageParams struct {
	Conversation      domain.WhatsAppConversation
	MessageID         string
	TenantID          string
	Recipient         string
	DriverName        string
	MessageType       string
	Text              string
	TemplateName      string
	MediaType         string
	MediaID           string
	MediaLink         string
	Caption           string
	ProviderMessageID string
	Status            string
	Payload           map[string]any
	SentTemplate      bool
}

func resolveNotificationTenant(tenantID, defaultTenant string) (string, error) {
	resolved := strings.TrimSpace(tenantID)
	if resolved == "" {
		resolved = strings.TrimSpace(defaultTenant)
	}
	if resolved == "" {
		return "", ErrTenantIDRequired
	}
	return resolved, nil
}

func requireOpenConversation(ctx context.Context, repository WhatsAppConversationRepository, tenantID, recipient string, now time.Time) (domain.WhatsAppConversation, error) {
	conversation, ok, err := repository.FindConversationByTenantAndDriverPhone(ctx, tenantID, normalizeConversationPhone(recipient))
	if err != nil {
		return domain.WhatsAppConversation{}, err
	}
	if !ok {
		return domain.WhatsAppConversation{}, ErrWhatsAppConversationNotFound
	}
	if conversation.IsLocked(now) {
		return domain.WhatsAppConversation{}, ErrWhatsAppConversationLocked
	}
	return conversation, nil
}

func recordOutboundConversationMessage(ctx context.Context, repository WhatsAppConversationRepository, clock Clock, idGenerator IDGenerator, params outboundConversationMessageParams) (domain.WhatsAppConversation, domain.WhatsAppConversationMessage, error) {
	now := clock.Now().UTC()
	conversation := applyOutboundToConversation(params, now, idGenerator)

	savedConversation, err := repository.SaveConversation(ctx, conversation)
	if err != nil {
		return domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}

	messageRecord, err := repository.SaveMessage(ctx, domain.WhatsAppConversationMessage{
		ID:                firstNonEmpty(strings.TrimSpace(params.MessageID), idGenerator.New("wam")),
		TenantID:          strings.TrimSpace(params.TenantID),
		ConversationID:    savedConversation.ID,
		ProviderMessageID: strings.TrimSpace(params.ProviderMessageID),
		Direction:         domain.WhatsAppDirectionOutbound,
		MessageType:       strings.TrimSpace(params.MessageType),
		Status:            strings.TrimSpace(params.Status),
		ToPhone:           normalizeConversationPhone(params.Recipient),
		Text:              strings.TrimSpace(params.Text),
		TemplateName:      strings.TrimSpace(params.TemplateName),
		MediaType:         strings.TrimSpace(params.MediaType),
		MediaID:           strings.TrimSpace(params.MediaID),
		MediaLink:         strings.TrimSpace(params.MediaLink),
		Caption:           strings.TrimSpace(params.Caption),
		Payload:           cloneAnyMap(params.Payload),
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		return domain.WhatsAppConversation{}, domain.WhatsAppConversationMessage{}, err
	}
	return savedConversation, messageRecord, nil
}

func applyOutboundToConversation(params outboundConversationMessageParams, now time.Time, idGenerator IDGenerator) domain.WhatsAppConversation {
	conversation := params.Conversation
	if strings.TrimSpace(conversation.ID) == "" {
		conversation = domain.WhatsAppConversation{
			ID:          idGenerator.New("wac"),
			TenantID:    strings.TrimSpace(params.TenantID),
			DriverPhone: normalizeConversationPhone(params.Recipient),
			CreatedAt:   now,
		}
	}
	if conversation.CreatedAt.IsZero() {
		conversation.CreatedAt = now
	}
	if strings.TrimSpace(params.DriverName) != "" {
		conversation.DriverName = strings.TrimSpace(params.DriverName)
	}
	conversation.TenantID = strings.TrimSpace(params.TenantID)
	conversation.DriverPhone = normalizeConversationPhone(params.Recipient)
	conversation.LastOutboundMessageAt = timePointer(now)
	conversation.LastMessageAt = timePointer(now)
	conversation.LastMessageDirection = domain.WhatsAppDirectionOutbound
	conversation.LastMessageType = strings.TrimSpace(params.MessageType)
	conversation.LastMessagePreview = buildConversationPreview(params.MessageType, params.Text, params.TemplateName, params.Caption)
	if params.SentTemplate {
		conversation.LastTemplateSentAt = timePointer(now)
	}
	conversation.UpdatedAt = now
	return conversation
}

func buildMediaOutboxContent(mediaType, mediaID, mediaLink, caption string) string {
	payload, err := json.Marshal(map[string]any{
		"type":       strings.TrimSpace(mediaType),
		"media_id":   strings.TrimSpace(mediaID),
		"media_link": strings.TrimSpace(mediaLink),
		"caption":    strings.TrimSpace(caption),
	})
	if err != nil {
		return strings.TrimSpace(mediaType)
	}
	return string(payload)
}

func isSupportedOutboundMediaType(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image", "video", "audio", "document":
		return true
	default:
		return false
	}
}
