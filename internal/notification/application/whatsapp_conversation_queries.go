package application

import (
	"context"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/domain"
)

type ListWhatsAppConversationsQuery struct {
	TenantID string
	Query    string
	State    string
}

type GetWhatsAppConversationQuery struct {
	TenantID       string
	ConversationID string
}

type ListWhatsAppConversationMessagesQuery struct {
	TenantID       string
	ConversationID string
}

type ListWhatsAppConversationsUseCase struct {
	repository    WhatsAppConversationRepository
	clock         Clock
	defaultTenant string
}

type GetWhatsAppConversationUseCase struct {
	repository    WhatsAppConversationRepository
	defaultTenant string
}

type ListWhatsAppConversationMessagesUseCase struct {
	repository    WhatsAppConversationRepository
	defaultTenant string
}

func NewListWhatsAppConversationsUseCase(repository WhatsAppConversationRepository, clock Clock, defaultTenant string) *ListWhatsAppConversationsUseCase {
	return &ListWhatsAppConversationsUseCase{repository: repository, clock: clock, defaultTenant: defaultTenant}
}

func NewGetWhatsAppConversationUseCase(repository WhatsAppConversationRepository, defaultTenant string) *GetWhatsAppConversationUseCase {
	return &GetWhatsAppConversationUseCase{repository: repository, defaultTenant: defaultTenant}
}

func NewListWhatsAppConversationMessagesUseCase(repository WhatsAppConversationRepository, defaultTenant string) *ListWhatsAppConversationMessagesUseCase {
	return &ListWhatsAppConversationMessagesUseCase{repository: repository, defaultTenant: defaultTenant}
}

func (u *ListWhatsAppConversationsUseCase) Execute(ctx context.Context, query ListWhatsAppConversationsQuery) ([]domain.WhatsAppConversation, error) {
	tenantID, err := resolveNotificationTenant(query.TenantID, u.defaultTenant)
	if err != nil {
		return nil, err
	}
	conversations, err := u.repository.ListConversationsByTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	state := strings.ToLower(strings.TrimSpace(query.State))
	needle := strings.ToLower(strings.TrimSpace(query.Query))
	filtered := make([]domain.WhatsAppConversation, 0, len(conversations))
	for _, conversation := range conversations {
		if needle != "" && !conversationMatchesQuery(conversation, needle) {
			continue
		}
		if state == "open" && conversation.IsLocked(u.clock.Now()) {
			continue
		}
		if state == "locked" && !conversation.IsLocked(u.clock.Now()) {
			continue
		}
		filtered = append(filtered, conversation)
	}
	return filtered, nil
}

func (u *GetWhatsAppConversationUseCase) Execute(ctx context.Context, query GetWhatsAppConversationQuery) (domain.WhatsAppConversation, error) {
	tenantID, err := resolveNotificationTenant(query.TenantID, u.defaultTenant)
	if err != nil {
		return domain.WhatsAppConversation{}, err
	}
	if strings.TrimSpace(query.ConversationID) == "" {
		return domain.WhatsAppConversation{}, ErrWhatsAppConversationIDRequired
	}
	conversation, ok, err := u.repository.FindConversationByTenantAndID(ctx, tenantID, query.ConversationID)
	if err != nil {
		return domain.WhatsAppConversation{}, err
	}
	if !ok {
		return domain.WhatsAppConversation{}, ErrWhatsAppConversationNotFound
	}
	return conversation, nil
}

func (u *ListWhatsAppConversationMessagesUseCase) Execute(ctx context.Context, query ListWhatsAppConversationMessagesQuery) (domain.WhatsAppConversation, []domain.WhatsAppConversationMessage, error) {
	conversation, err := NewGetWhatsAppConversationUseCase(u.repository, u.defaultTenant).Execute(ctx, GetWhatsAppConversationQuery(query))
	if err != nil {
		return domain.WhatsAppConversation{}, nil, err
	}
	messages, err := u.repository.ListMessagesByConversation(ctx, conversation.TenantID, conversation.ID)
	if err != nil {
		return domain.WhatsAppConversation{}, nil, err
	}
	return conversation, messages, nil
}

func conversationMatchesQuery(conversation domain.WhatsAppConversation, needle string) bool {
	if strings.Contains(strings.ToLower(conversation.DriverPhone), needle) {
		return true
	}
	if strings.Contains(strings.ToLower(conversation.DriverName), needle) {
		return true
	}
	return strings.Contains(strings.ToLower(conversation.LastMessagePreview), needle)
}
