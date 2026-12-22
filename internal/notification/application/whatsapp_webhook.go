package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
	"github.com/truckmoov/services-go/pkg/activitylog"
	"github.com/truckmoov/services-go/pkg/identity"
)

type HandleWhatsAppWebhookCommand struct {
	Payload []byte
}

type ActivityPublisher interface {
	Publish(ctx context.Context, command activitylog.PublishCommand) error
}

type HandleWhatsAppWebhookUseCase struct {
	repository                WhatsAppConversationRepository
	outboxRepository          OutboxRepository
	accountRepository         WhatsAppAccountRepository
	messageProvider           MessageProvider
	driverStatusRequestSender DriverStatusRequestSender
	eventPublisher            DeliveryEventPublisher
	activityPublisher         ActivityPublisher
	clock                     Clock
	idGenerator               IDGenerator
	campaignReceipts          *ApplyCampaignReceiptUseCase
	accountRefresher          AccountRefresher
	platform                  *PlatformMessagingNotifier
	mediaDownloader           WhatsAppMediaDownloader
	waybillClient             WaybillCaptureClient
	charger                   UsageCharger
	usage                     MessageUsagePublisher
}

func (u *HandleWhatsAppWebhookUseCase) WithUsagePublisher(usage MessageUsagePublisher) *HandleWhatsAppWebhookUseCase {
	u.usage = usage
	return u
}

func (u *HandleWhatsAppWebhookUseCase) WithCharger(charger UsageCharger) *HandleWhatsAppWebhookUseCase {
	u.charger = charger
	return u
}

func (u *HandleWhatsAppWebhookUseCase) WithCampaignReceipts(receipts *ApplyCampaignReceiptUseCase) *HandleWhatsAppWebhookUseCase {
	u.campaignReceipts = receipts
	return u
}

func (u *HandleWhatsAppWebhookUseCase) WithPlatformMessaging(notifier *PlatformMessagingNotifier) *HandleWhatsAppWebhookUseCase {
	u.platform = notifier
	return u
}

func (u *HandleWhatsAppWebhookUseCase) WithWaybillCapture(downloader WhatsAppMediaDownloader, client WaybillCaptureClient) *HandleWhatsAppWebhookUseCase {
	u.mediaDownloader = downloader
	u.waybillClient = client
	return u
}

func NewHandleWhatsAppWebhookUseCase(repository WhatsAppConversationRepository, outboxRepository OutboxRepository, accountRepository WhatsAppAccountRepository, messageProvider MessageProvider, driverStatusRequestSender DriverStatusRequestSender, eventPublisher DeliveryEventPublisher, activityPublisher ActivityPublisher, clock Clock, idGenerator IDGenerator) *HandleWhatsAppWebhookUseCase {
	return &HandleWhatsAppWebhookUseCase{
		repository:                repository,
		outboxRepository:          outboxRepository,
		accountRepository:         accountRepository,
		messageProvider:           messageProvider,
		driverStatusRequestSender: driverStatusRequestSender,
		eventPublisher:            eventPublisher,
		activityPublisher:         activityPublisher,
		clock:                     clock,
		idGenerator:               idGenerator,
	}
}

func (u *HandleWhatsAppWebhookUseCase) Execute(ctx context.Context, command HandleWhatsAppWebhookCommand) (int, error) {
	var payload whatsAppWebhookPayload
	if err := json.Unmarshal(command.Payload, &payload); err != nil {
		return 0, fmt.Errorf("decode whatsapp webhook: %w", err)
	}

	processed := 0
	for _, entry := range payload.Entry {
		for _, change := range entry.Changes {
			u.refreshAccountOnChange(ctx, entry.ID, change.Field)
			handled, err := u.handleChange(ctx, change)
			processed += handled
			if err != nil {
				return processed, err
			}
		}
	}
	return processed, nil
}

func (u *HandleWhatsAppWebhookUseCase) handleChange(ctx context.Context, change whatsAppWebhookChange) (int, error) {
	contactNames := map[string]string{}
	for _, contact := range change.Value.Contacts {
		if waID := normalizeConversationPhone(contact.WAID); waID != "" {
			contactNames[waID] = strings.TrimSpace(contact.Profile.Name)
		}
	}
	processed := 0
	for _, status := range change.Value.Statuses {
		handled, err := u.applyWebhookStatus(ctx, status)
		if err != nil {
			return processed, err
		}
		processed += handled
	}
	for _, message := range change.Value.Messages {
		stored, err := u.handleInbound(ctx, change.Value.Metadata, message, contactNames)
		if err != nil {
			return processed, err
		}
		if stored {
			processed++
		}
	}
	return processed, nil
}

func (u *HandleWhatsAppWebhookUseCase) handleInbound(ctx context.Context, metadata whatsAppWebhookMetadata, message whatsAppWebhookMessage, contactNames map[string]string) (bool, error) {
	if u.alreadyStored(ctx, message.ID) {
		return false, nil
	}
	phoneNumberID := strings.TrimSpace(metadata.PhoneNumberID)
	conversation, ok, err := resolveWebhookConversation(ctx, u.repository, u.accountRepository, phoneNumberID, message)
	if err != nil {
		return false, err
	}
	if !ok {
		conversation, ok, err = u.openSystemConversation(ctx, phoneNumberID, message)
		if err != nil {
			return false, err
		}
	}
	if !ok {
		u.logDroppedInbound(ctx, phoneNumberID)
		return false, nil
	}

	receivedAt := parseWebhookTimestamp(message.Timestamp, u.clock.Now())
	wasLocked := conversation.IsLocked(receivedAt)
	preview, messageType, mediaType, mediaID, mediaLink, caption, payloadMap := extractWebhookMessageDetails(message)
	fromPhone := normalizeConversationPhone(message.From)
	if name := strings.TrimSpace(contactNames[fromPhone]); name != "" && strings.TrimSpace(conversation.DriverName) == "" {
		conversation.DriverName = name
	}
	conversation.LastInboundMessageAt = timePointer(receivedAt)
	conversation.WindowExpiresAt = timePointer(receivedAt.Add(whatsAppConversationWindow))
	conversation.LastMessageAt = timePointer(receivedAt)
	conversation.LastMessagePreview = preview
	conversation.LastMessageDirection = domain.WhatsAppDirectionInbound
	conversation.LastMessageType = messageType
	conversation.UpdatedAt = receivedAt.UTC()
	savedConversation, err := u.repository.SaveConversation(ctx, conversation)
	if err != nil {
		return false, err
	}

	messageRecord, err := u.repository.SaveMessage(ctx, domain.WhatsAppConversationMessage{
		ID:                u.idGenerator.New("wam"),
		TenantID:          savedConversation.TenantID,
		ConversationID:    savedConversation.ID,
		ProviderMessageID: strings.TrimSpace(message.ID),
		Direction:         domain.WhatsAppDirectionInbound,
		MessageType:       messageType,
		Status:            "received",
		FromPhone:         fromPhone,
		ToPhone:           strings.TrimSpace(metadata.DisplayPhoneNumber),
		Text:              preview,
		MediaType:         mediaType,
		MediaID:           mediaID,
		MediaLink:         mediaLink,
		Caption:           caption,
		Payload:           payloadMap,
		CreatedAt:         receivedAt.UTC(),
		UpdatedAt:         receivedAt.UTC(),
	})
	if err != nil {
		return false, err
	}
	if keyword, ok := extractDriverStatusKeyword(message, preview, payloadMap); ok {
		updatedMessage, err := u.recordDriverStatusRequestFromWebhook(ctx, savedConversation, messageRecord, keyword, preview, messageContextID(message), receivedAt)
		if err == nil {
			messageRecord = updatedMessage
		}
		warnOnError("driver_status_request_failed", err, "message_id", messageRecord.ID)
	} else if strings.EqualFold(mediaType, "image") && strings.TrimSpace(mediaID) != "" {
		u.captureWaybillFromMessage(ctx, savedConversation.TenantID, mediaID, fromPhone, receivedAt)
	}
	u.platform.MessageCreated(ctx, messageRecord)
	u.platform.ConversationUpdated(ctx, savedConversation)
	u.announceInbound(ctx, savedConversation, messageRecord, fromPhone, messageType, preview, receivedAt, wasLocked)
	return true, nil
}

func (u *HandleWhatsAppWebhookUseCase) announceInbound(ctx context.Context, conversation domain.WhatsAppConversation, message domain.WhatsAppConversationMessage, fromPhone, messageType, preview string, receivedAt time.Time, wasLocked bool) {
	actorID := firstNonEmpty(fromPhone, conversation.DriverPhone)
	u.publishActivity(ctx, activitylog.PublishCommand{
		TenantID:   conversation.TenantID,
		Service:    "notification",
		Action:     "whatsapp.message.received",
		EntityType: "message",
		EntityID:   message.ID,
		Summary:    "Driver replied on WhatsApp",
		ActorID:    actorID,
		ActorRole:  "driver",
		OccurredAt: receivedAt,
		Metadata: map[string]any{
			"conversation_id":     conversation.ID,
			"provider_message_id": message.ProviderMessageID,
			"from_phone":          fromPhone,
			"message_type":        messageType,
			"preview":             preview,
		},
	})
	if !wasLocked {
		return
	}
	windowExpiresAt := ""
	if conversation.WindowExpiresAt != nil {
		windowExpiresAt = conversation.WindowExpiresAt.UTC().Format(time.RFC3339)
	}
	u.publishActivity(ctx, activitylog.PublishCommand{
		TenantID:   conversation.TenantID,
		Service:    "notification",
		Action:     "whatsapp.conversation.window.opened",
		EntityType: "conversation",
		EntityID:   conversation.ID,
		Summary:    "WhatsApp conversation opened by driver reply",
		ActorID:    actorID,
		ActorRole:  "driver",
		OccurredAt: receivedAt,
		Metadata: map[string]any{
			"driver_phone":        conversation.DriverPhone,
			"window_expires_at":   windowExpiresAt,
			"source_message_id":   message.ID,
			"provider_message_id": message.ProviderMessageID,
		},
	})
}

func (u *HandleWhatsAppWebhookUseCase) publishActivity(ctx context.Context, command activitylog.PublishCommand) {
	if u.activityPublisher == nil {
		return
	}
	if command.OccurredAt.IsZero() {
		command.OccurredAt = u.clock.Now()
	}
	warnOnError("activity_publish_failed", u.activityPublisher.Publish(ctx, command))
}

func (u *HandleWhatsAppWebhookUseCase) openSystemConversation(ctx context.Context, phoneNumberID string, message whatsAppWebhookMessage) (domain.WhatsAppConversation, bool, error) {
	phone := normalizeConversationPhone(message.From)
	if u.platform == nil || u.accountRepository == nil || phoneNumberID == "" || phone == "" {
		return domain.WhatsAppConversation{}, false, nil
	}
	account, ok, err := u.accountRepository.FindAccountByPhoneNumberID(ctx, phoneNumberID)
	if err != nil || !ok || account.TenantID != identity.SystemTenantID {
		return domain.WhatsAppConversation{}, false, err
	}
	now := parseWebhookTimestamp(message.Timestamp, u.clock.Now())
	return domain.WhatsAppConversation{
		ID:          u.idGenerator.New("wac"),
		TenantID:    identity.SystemTenantID,
		DriverPhone: phone,
		CreatedAt:   now,
		UpdatedAt:   now,
	}, true, nil
}

type whatsAppWebhookPayload struct {
	Entry []struct {
		ID      string                  `json:"id"`
		Changes []whatsAppWebhookChange `json:"changes"`
	} `json:"entry"`
}

type whatsAppWebhookChange struct {
	Field string `json:"field"`
	Value struct {
		Metadata whatsAppWebhookMetadata `json:"metadata"`
		Contacts []struct {
			Profile struct {
				Name string `json:"name"`
			} `json:"profile"`
			WAID string `json:"wa_id"`
		} `json:"contacts"`
		Messages []whatsAppWebhookMessage `json:"messages"`
		Statuses []whatsAppWebhookStatus  `json:"statuses"`
	} `json:"value"`
}

type whatsAppWebhookMetadata struct {
	DisplayPhoneNumber string `json:"display_phone_number"`
	PhoneNumberID      string `json:"phone_number_id"`
}

type whatsAppWebhookMessage struct {
	ID        string `json:"id"`
	From      string `json:"from"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Context   *struct {
		ID string `json:"id"`
	} `json:"context"`
	Text *struct {
		Body string `json:"body"`
	} `json:"text"`
	Button *struct {
		Text    string `json:"text"`
		Payload string `json:"payload"`
	} `json:"button"`
	Interactive *struct {
		Type        string `json:"type"`
		ButtonReply *struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"button_reply"`
		ListReply *struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			Description string `json:"description"`
		} `json:"list_reply"`
	} `json:"interactive"`
	Image *struct {
		ID       string `json:"id"`
		Caption  string `json:"caption"`
		MimeType string `json:"mime_type"`
	} `json:"image"`
	Video *struct {
		ID       string `json:"id"`
		Caption  string `json:"caption"`
		MimeType string `json:"mime_type"`
	} `json:"video"`
	Audio *struct {
		ID       string `json:"id"`
		MimeType string `json:"mime_type"`
	} `json:"audio"`
	Document *struct {
		ID       string `json:"id"`
		Caption  string `json:"caption"`
		Filename string `json:"filename"`
		MimeType string `json:"mime_type"`
	} `json:"document"`
}

type whatsAppWebhookStatus struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	Timestamp    string `json:"timestamp"`
	RecipientID  string `json:"recipient_id"`
	Conversation *struct {
		ID     string `json:"id"`
		Origin *struct {
			Type string `json:"type"`
		} `json:"origin"`
	} `json:"conversation"`
	Pricing map[string]any   `json:"pricing"`
	Errors  []map[string]any `json:"errors"`
}

func resolveWebhookConversation(ctx context.Context, repository WhatsAppConversationRepository, accountRepository WhatsAppAccountRepository, phoneNumberID string, message whatsAppWebhookMessage) (domain.WhatsAppConversation, bool, error) {
	if message.Context != nil && strings.TrimSpace(message.Context.ID) != "" {
		originalMessage, ok, err := repository.FindMessageByProviderMessageID(ctx, strings.TrimSpace(message.Context.ID))
		if err != nil {
			return domain.WhatsAppConversation{}, false, err
		}
		if ok {
			conversation, ok, err := repository.FindConversationByTenantAndID(ctx, originalMessage.TenantID, originalMessage.ConversationID)
			return conversation, ok, err
		}
	}
	if strings.TrimSpace(phoneNumberID) != "" && accountRepository != nil {
		account, ok, err := accountRepository.FindAccountByPhoneNumberID(ctx, strings.TrimSpace(phoneNumberID))
		if err != nil {
			return domain.WhatsAppConversation{}, false, err
		}
		if ok {
			return repository.FindMostRecentConversationByTenantAndDriverPhone(ctx, account.TenantID, normalizeConversationPhone(message.From))
		}
	}
	// No cross-tenant fallback: drivers work for several carriers, so a guess would leak replies across tenants.
	return domain.WhatsAppConversation{}, false, nil
}

func extractWebhookMessageDetails(message whatsAppWebhookMessage) (preview, messageType, mediaType, mediaID, mediaLink, caption string, payload map[string]any) {
	messageType = strings.ToLower(strings.TrimSpace(message.Type))
	payload = map[string]any{
		"type": messageType,
	}
	switch messageType {
	case "text":
		if message.Text != nil {
			preview = strings.TrimSpace(message.Text.Body)
			payload["body"] = preview
		}
	case "button":
		if message.Button != nil {
			preview = firstNonEmpty(message.Button.Text, message.Button.Payload)
			payload["text"] = strings.TrimSpace(message.Button.Text)
			payload["payload"] = strings.TrimSpace(message.Button.Payload)
		}
	case "interactive":
		if message.Interactive != nil {
			if message.Interactive.ButtonReply != nil {
				preview = firstNonEmpty(message.Interactive.ButtonReply.Title, message.Interactive.ButtonReply.ID)
				payload["button_reply"] = map[string]any{"id": strings.TrimSpace(message.Interactive.ButtonReply.ID), "title": strings.TrimSpace(message.Interactive.ButtonReply.Title)}
			} else if message.Interactive.ListReply != nil {
				preview = firstNonEmpty(message.Interactive.ListReply.Title, message.Interactive.ListReply.Description, message.Interactive.ListReply.ID)
				payload["list_reply"] = map[string]any{"id": strings.TrimSpace(message.Interactive.ListReply.ID), "title": strings.TrimSpace(message.Interactive.ListReply.Title), "description": strings.TrimSpace(message.Interactive.ListReply.Description)}
			}
		}
	case "image":
		mediaType = "image"
		if message.Image != nil {
			mediaID = strings.TrimSpace(message.Image.ID)
			caption = strings.TrimSpace(message.Image.Caption)
			preview = buildConversationPreview("image", "", "", caption)
			payload["media_id"] = mediaID
			payload["caption"] = caption
			payload["mime_type"] = strings.TrimSpace(message.Image.MimeType)
		}
	case "video":
		mediaType = "video"
		if message.Video != nil {
			mediaID = strings.TrimSpace(message.Video.ID)
			caption = strings.TrimSpace(message.Video.Caption)
			preview = buildConversationPreview("video", "", "", caption)
			payload["media_id"] = mediaID
			payload["caption"] = caption
			payload["mime_type"] = strings.TrimSpace(message.Video.MimeType)
		}
	case "audio":
		mediaType = "audio"
		if message.Audio != nil {
			mediaID = strings.TrimSpace(message.Audio.ID)
			preview = buildConversationPreview("audio", "", "", "")
			payload["media_id"] = mediaID
			payload["mime_type"] = strings.TrimSpace(message.Audio.MimeType)
		}
	case "document":
		mediaType = "document"
		if message.Document != nil {
			mediaID = strings.TrimSpace(message.Document.ID)
			caption = strings.TrimSpace(message.Document.Caption)
			preview = buildConversationPreview("document", "", "", caption)
			payload["media_id"] = mediaID
			payload["caption"] = caption
			payload["filename"] = strings.TrimSpace(message.Document.Filename)
			payload["mime_type"] = strings.TrimSpace(message.Document.MimeType)
		}
	default:
		preview = truncatePreview(messageType)
	}
	if strings.TrimSpace(preview) == "" {
		preview = truncatePreview(messageType)
	}
	return preview, messageType, mediaType, mediaID, mediaLink, caption, payload
}

func parseWebhookTimestamp(raw string, fallback time.Time) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback.UTC()
	}
	seconds, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return fallback.UTC()
	}
	return time.Unix(seconds, 0).UTC()
}
