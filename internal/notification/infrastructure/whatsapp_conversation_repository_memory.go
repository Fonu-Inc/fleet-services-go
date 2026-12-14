package infrastructure

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type InMemoryWhatsAppConversationRepository struct {
	mu               sync.RWMutex
	conversations    map[string]domain.WhatsAppConversation
	byTenantPhone    map[string]string
	messages         map[string]domain.WhatsAppConversationMessage
	providerMessages map[string]string
	clientMessages   map[string]string
}

func NewInMemoryWhatsAppConversationRepository() *InMemoryWhatsAppConversationRepository {
	return &InMemoryWhatsAppConversationRepository{
		conversations:    map[string]domain.WhatsAppConversation{},
		byTenantPhone:    map[string]string{},
		messages:         map[string]domain.WhatsAppConversationMessage{},
		providerMessages: map[string]string{},
		clientMessages:   map[string]string{},
	}
}

func (r *InMemoryWhatsAppConversationRepository) EnsureSchema(context.Context) error { return nil }

func (r *InMemoryWhatsAppConversationRepository) SaveConversation(_ context.Context, conversation domain.WhatsAppConversation) (domain.WhatsAppConversation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := tenantPhoneKey(conversation.TenantID, conversation.DriverPhone)
	if existingID, ok := r.byTenantPhone[key]; ok {
		existing := r.conversations[existingID]
		conversation.ID = existing.ID
		if strings.TrimSpace(conversation.DriverName) == "" {
			conversation.DriverName = existing.DriverName
		}
		if conversation.LastInboundMessageAt == nil {
			conversation.LastInboundMessageAt = cloneTime(existing.LastInboundMessageAt)
		}
		if conversation.LastOutboundMessageAt == nil {
			conversation.LastOutboundMessageAt = cloneTime(existing.LastOutboundMessageAt)
		}
		if conversation.LastTemplateSentAt == nil {
			conversation.LastTemplateSentAt = cloneTime(existing.LastTemplateSentAt)
		}
		if conversation.WindowExpiresAt == nil {
			conversation.WindowExpiresAt = cloneTime(existing.WindowExpiresAt)
		}
		if conversation.LastMessageAt == nil {
			conversation.LastMessageAt = cloneTime(existing.LastMessageAt)
		}
		if strings.TrimSpace(conversation.LastMessagePreview) == "" {
			conversation.LastMessagePreview = existing.LastMessagePreview
		}
		if strings.TrimSpace(conversation.LastMessageDirection) == "" {
			conversation.LastMessageDirection = existing.LastMessageDirection
		}
		if strings.TrimSpace(conversation.LastMessageType) == "" {
			conversation.LastMessageType = existing.LastMessageType
		}
		if conversation.LastReadAt == nil {
			conversation.LastReadAt = cloneTime(existing.LastReadAt)
		}
		if conversation.CreatedAt.IsZero() {
			conversation.CreatedAt = existing.CreatedAt
		}
		conversation = keepNewerActivity(existing, conversation)
		conversation.Status = reopenedStatus(existing, conversation)
		conversation.Priority = existing.Priority
		conversation.AssigneeUserID = existing.AssigneeUserID
		conversation.Tags = existing.Tags
		conversation.MarkedUnread = existing.MarkedUnread
	}
	if conversation.CreatedAt.IsZero() {
		conversation.CreatedAt = time.Now().UTC()
	}
	if conversation.UpdatedAt.IsZero() {
		conversation.UpdatedAt = conversation.CreatedAt
	}
	r.conversations[conversation.ID] = cloneConversation(conversation)
	r.byTenantPhone[key] = conversation.ID
	return cloneConversation(conversation), nil
}

func (r *InMemoryWhatsAppConversationRepository) FindConversationByTenantAndID(_ context.Context, tenantID, id string) (domain.WhatsAppConversation, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	conversation, ok := r.conversations[strings.TrimSpace(id)]
	if !ok || conversation.TenantID != strings.TrimSpace(tenantID) {
		return domain.WhatsAppConversation{}, false, nil
	}
	return cloneConversation(conversation), true, nil
}

func (r *InMemoryWhatsAppConversationRepository) FindConversationByTenantAndDriverPhone(_ context.Context, tenantID, driverPhone string) (domain.WhatsAppConversation, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.byTenantPhone[tenantPhoneKey(tenantID, driverPhone)]
	if !ok {
		return domain.WhatsAppConversation{}, false, nil
	}
	conversation := r.conversations[id]
	return cloneConversation(conversation), true, nil
}

func (r *InMemoryWhatsAppConversationRepository) FindMostRecentConversationByTenantAndDriverPhone(_ context.Context, tenantID, driverPhone string) (domain.WhatsAppConversation, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var latest domain.WhatsAppConversation
	found := false
	for _, conversation := range r.conversations {
		if conversation.TenantID != strings.TrimSpace(tenantID) || conversation.DriverPhone != strings.TrimSpace(driverPhone) {
			continue
		}
		if !found || conversation.UpdatedAt.After(latest.UpdatedAt) {
			latest = conversation
			found = true
		}
	}
	if !found {
		return domain.WhatsAppConversation{}, false, nil
	}
	return cloneConversation(latest), true, nil
}

func (r *InMemoryWhatsAppConversationRepository) ListConversationsByTenant(_ context.Context, tenantID string) ([]domain.WhatsAppConversation, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	conversations := make([]domain.WhatsAppConversation, 0)
	for _, conversation := range r.conversations {
		if conversation.TenantID == strings.TrimSpace(tenantID) {
			conversations = append(conversations, cloneConversation(conversation))
		}
	}
	sort.Slice(conversations, func(i, j int) bool {
		left := conversations[i].UpdatedAt
		right := conversations[j].UpdatedAt
		if conversations[i].LastMessageAt != nil {
			left = conversations[i].LastMessageAt.UTC()
		}
		if conversations[j].LastMessageAt != nil {
			right = conversations[j].LastMessageAt.UTC()
		}
		return left.After(right)
	})
	return conversations, nil
}

func (r *InMemoryWhatsAppConversationRepository) SaveMessage(_ context.Context, message domain.WhatsAppConversationMessage) (domain.WhatsAppConversationMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.TrimSpace(message.ProviderMessageID) != "" {
		if existingID, ok := r.providerMessages[strings.TrimSpace(message.ProviderMessageID)]; ok {
			existing := r.messages[existingID]
			message.ID = existing.ID
		}
	}
	if clientKey := clientMessageKey(message.TenantID, message.ClientMessageID); message.ClientMessageID != "" {
		if existingID, taken := r.clientMessages[clientKey]; taken && existingID != message.ID {
			return domain.WhatsAppConversationMessage{}, errDuplicateClientMessageID
		}
		r.clientMessages[clientKey] = message.ID
	}
	r.messages[message.ID] = cloneConversationMessage(message)
	if strings.TrimSpace(message.ProviderMessageID) != "" {
		r.providerMessages[strings.TrimSpace(message.ProviderMessageID)] = message.ID
	}
	return cloneConversationMessage(message), nil
}

func (r *InMemoryWhatsAppConversationRepository) ListMessagesByConversation(_ context.Context, tenantID, conversationID string) ([]domain.WhatsAppConversationMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	messages := make([]domain.WhatsAppConversationMessage, 0)
	for _, message := range r.messages {
		if message.TenantID == strings.TrimSpace(tenantID) && message.ConversationID == strings.TrimSpace(conversationID) {
			messages = append(messages, cloneConversationMessage(message))
		}
	}
	sort.Slice(messages, func(i, j int) bool {
		return messages[i].CreatedAt.Before(messages[j].CreatedAt)
	})
	return messages, nil
}

func (r *InMemoryWhatsAppConversationRepository) FindMessageByProviderMessageID(_ context.Context, providerMessageID string) (domain.WhatsAppConversationMessage, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.providerMessages[strings.TrimSpace(providerMessageID)]
	if !ok {
		return domain.WhatsAppConversationMessage{}, false, nil
	}
	message := r.messages[id]
	return cloneConversationMessage(message), true, nil
}

func tenantPhoneKey(tenantID, driverPhone string) string {
	return strings.TrimSpace(tenantID) + "::" + strings.TrimSpace(driverPhone)
}

func cloneConversation(conversation domain.WhatsAppConversation) domain.WhatsAppConversation {
	conversation.Tags = append([]string(nil), conversation.Tags...)
	conversation.LastInboundMessageAt = cloneTime(conversation.LastInboundMessageAt)
	conversation.LastOutboundMessageAt = cloneTime(conversation.LastOutboundMessageAt)
	conversation.LastTemplateSentAt = cloneTime(conversation.LastTemplateSentAt)
	conversation.WindowExpiresAt = cloneTime(conversation.WindowExpiresAt)
	conversation.LastMessageAt = cloneTime(conversation.LastMessageAt)
	conversation.LastReadAt = cloneTime(conversation.LastReadAt)
	return conversation
}

func cloneConversationMessage(message domain.WhatsAppConversationMessage) domain.WhatsAppConversationMessage {
	if message.Payload != nil {
		payload := make(map[string]any, len(message.Payload))
		for key, value := range message.Payload {
			payload[key] = value
		}
		message.Payload = payload
	}
	return message
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil || value.IsZero() {
		return nil
	}
	cloned := value.UTC()
	return &cloned
}

func reopenedStatus(existing, saved domain.WhatsAppConversation) string {
	writtenAgain := saved.LastInboundMessageAt != nil && (existing.LastInboundMessageAt == nil || saved.LastInboundMessageAt.After(*existing.LastInboundMessageAt))
	if existing.Status == domain.ConversationStatusResolved && writtenAgain {
		return domain.ConversationStatusOpen
	}
	return existing.Status
}

func keepNewerActivity(existing, saved domain.WhatsAppConversation) domain.WhatsAppConversation {
	summaryStale := existing.LastMessageAt != nil && saved.LastMessageAt != nil && saved.LastMessageAt.Before(*existing.LastMessageAt)
	if summaryStale {
		saved.LastMessagePreview = existing.LastMessagePreview
		saved.LastMessageDirection = existing.LastMessageDirection
		saved.LastMessageType = existing.LastMessageType
	}
	saved.LastInboundMessageAt = laterOf(existing.LastInboundMessageAt, saved.LastInboundMessageAt)
	saved.LastOutboundMessageAt = laterOf(existing.LastOutboundMessageAt, saved.LastOutboundMessageAt)
	saved.LastTemplateSentAt = laterOf(existing.LastTemplateSentAt, saved.LastTemplateSentAt)
	saved.WindowExpiresAt = laterOf(existing.WindowExpiresAt, saved.WindowExpiresAt)
	saved.LastMessageAt = laterOf(existing.LastMessageAt, saved.LastMessageAt)
	return saved
}

func laterOf(a, b *time.Time) *time.Time {
	if a == nil {
		return cloneTime(b)
	}
	if b == nil || a.After(*b) {
		return cloneTime(a)
	}
	return cloneTime(b)
}
