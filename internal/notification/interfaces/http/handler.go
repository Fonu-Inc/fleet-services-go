package notificationhttp

import (
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/notification/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
	"github.com/truckmoov/services-go/pkg/identity"
)

type Handler struct {
	sendMessageUseCase                      *application.SendMessageUseCase
	retryMessageUseCase                     *application.RetryMessageUseCase
	createWhatsAppAccountUseCase            *application.ConnectWhatsAppAccountUseCase
	getWhatsAppAccountUseCase               *application.GetWhatsAppAccountUseCase
	disconnectWhatsAppAccountUseCase        *application.DisconnectWhatsAppAccountUseCase
	createWhatsAppTemplateUseCase           *application.CreateWhatsAppTemplateUseCase
	listWhatsAppTemplatesUseCase            *application.ListWhatsAppTemplatesUseCase
	sendOtherTemplateUseCase                *application.SendOtherTemplateUseCase
	sendJobInstructionUseCase               *application.SendJobInstructionUseCase
	sendWhatsAppTextMessageUseCase          *application.SendWhatsAppTextMessageUseCase
	sendWhatsAppMediaMessageUseCase         *application.SendWhatsAppMediaMessageUseCase
	listWhatsAppConversationsUseCase        *application.ListWhatsAppConversationsUseCase
	getWhatsAppConversationUseCase          *application.GetWhatsAppConversationUseCase
	listWhatsAppConversationMessagesUseCase *application.ListWhatsAppConversationMessagesUseCase
	handleWhatsAppWebhookUseCase            *application.HandleWhatsAppWebhookUseCase
	listDeliveryLogUseCase                  *application.ListDeliveryLogUseCase
	activityPublisher                       activityPublisher
	clock                                   application.Clock
	whatsAppWebhookVerifyToken              string
	whatsAppAppSecret                       string
	handleSMSReceiptUseCase                 *application.HandleSMSDeliveryReceiptUseCase
	smsWebhookToken                         string
	internalSendUseCase                     *application.InternalSendUseCase
	campaignRepository                      application.CampaignRepository
	createCampaignUseCase                   *application.CreateCampaignUseCase
	sendCampaignUseCase                     *application.SendCampaignUseCase
	listCampaignsUseCase                    *application.ListCampaignsUseCase
	suppressRecipientUseCase                *application.SuppressRecipientUseCase
	platformInbox                           *application.PlatformInboxQueries
	whatsAppConnector                       *application.WhatsAppConnector
	platformOutreach                        *application.PlatformTemplateSendUseCase
	deleteWhatsAppTemplateUseCase           *application.DeleteWhatsAppTemplateUseCase
	inboxTools                              *PlatformInboxTools
	preferences                             *application.NotificationPreferencesUseCase
	deadLetters                             *application.DeadLetters
	pushDevices                             *application.PushDevicesUseCase
}

func (h *Handler) WithCampaigns(
	repository application.CampaignRepository,
	create *application.CreateCampaignUseCase,
	send *application.SendCampaignUseCase,
	list *application.ListCampaignsUseCase,
	suppress *application.SuppressRecipientUseCase,
) *Handler {
	h.campaignRepository = repository
	h.createCampaignUseCase = create
	h.sendCampaignUseCase = send
	h.listCampaignsUseCase = list
	h.suppressRecipientUseCase = suppress
	return h
}

func NewHandler(
	sendMessageUseCase *application.SendMessageUseCase,
	retryMessageUseCase *application.RetryMessageUseCase,
	connectWhatsAppAccountUseCase *application.ConnectWhatsAppAccountUseCase,
	getWhatsAppAccountUseCase *application.GetWhatsAppAccountUseCase,
	disconnectWhatsAppAccountUseCase *application.DisconnectWhatsAppAccountUseCase,
	createWhatsAppTemplateUseCase *application.CreateWhatsAppTemplateUseCase,
	listWhatsAppTemplatesUseCase *application.ListWhatsAppTemplatesUseCase,
	sendOtherTemplateUseCase *application.SendOtherTemplateUseCase,
	sendJobInstructionUseCase *application.SendJobInstructionUseCase,
	sendWhatsAppTextMessageUseCase *application.SendWhatsAppTextMessageUseCase,
	sendWhatsAppMediaMessageUseCase *application.SendWhatsAppMediaMessageUseCase,
	listWhatsAppConversationsUseCase *application.ListWhatsAppConversationsUseCase,
	getWhatsAppConversationUseCase *application.GetWhatsAppConversationUseCase,
	listWhatsAppConversationMessagesUseCase *application.ListWhatsAppConversationMessagesUseCase,
	handleWhatsAppWebhookUseCase *application.HandleWhatsAppWebhookUseCase,
	listDeliveryLogUseCase *application.ListDeliveryLogUseCase,
	activityPublisher activityPublisher,
	clock application.Clock,
	whatsAppWebhookVerifyToken string,
	whatsAppAppSecret string,
) *Handler {
	return &Handler{
		sendMessageUseCase:                      sendMessageUseCase,
		retryMessageUseCase:                     retryMessageUseCase,
		createWhatsAppAccountUseCase:            connectWhatsAppAccountUseCase,
		getWhatsAppAccountUseCase:               getWhatsAppAccountUseCase,
		disconnectWhatsAppAccountUseCase:        disconnectWhatsAppAccountUseCase,
		createWhatsAppTemplateUseCase:           createWhatsAppTemplateUseCase,
		listWhatsAppTemplatesUseCase:            listWhatsAppTemplatesUseCase,
		sendOtherTemplateUseCase:                sendOtherTemplateUseCase,
		sendJobInstructionUseCase:               sendJobInstructionUseCase,
		sendWhatsAppTextMessageUseCase:          sendWhatsAppTextMessageUseCase,
		sendWhatsAppMediaMessageUseCase:         sendWhatsAppMediaMessageUseCase,
		listWhatsAppConversationsUseCase:        listWhatsAppConversationsUseCase,
		getWhatsAppConversationUseCase:          getWhatsAppConversationUseCase,
		listWhatsAppConversationMessagesUseCase: listWhatsAppConversationMessagesUseCase,
		handleWhatsAppWebhookUseCase:            handleWhatsAppWebhookUseCase,
		listDeliveryLogUseCase:                  listDeliveryLogUseCase,
		activityPublisher:                       activityPublisher,
		clock:                                   clock,
		whatsAppWebhookVerifyToken:              strings.TrimSpace(whatsAppWebhookVerifyToken),
		whatsAppAppSecret:                       strings.TrimSpace(whatsAppAppSecret),
	}
}

func (h *Handler) RegisterRoutes(routes *httpx.Routes) {
	routes.HandleFunc("/notify/health", []httpx.Audience{httpx.Public}, httpx.None(), h.health)
	routes.HandleFunc("/notify/docs", []httpx.Audience{httpx.Public}, httpx.None(), h.docsUI)
	routes.HandleFunc("/notify/docs/openapi.json", []httpx.Audience{httpx.Public}, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/docs/notification", []httpx.Audience{httpx.Public}, httpx.None(), h.docsUI)
	routes.HandleFunc("/docs/notification/openapi.json", []httpx.Audience{httpx.Public}, httpx.None(), h.docsOpenAPI)
	routes.HandleFunc("/notify/messages/send", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.messaging"), hiddenFromNoAccessCallers(h.sendMessage))
	routes.HandleFunc("/notify/internal/send", []httpx.Audience{httpx.Service}, httpx.None(), h.internalSend)
	routes.HandleFunc("/notify/messages/retry/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), hiddenFromNoAccessCallers(h.retryMessage))
	routes.HandleFunc("/notify/system/whatsapp/settings", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppSettings)
	routes.HandleFunc("/notify/system/whatsapp/settings/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppSettingsByPath)
	routes.HandleFunc("/notify/system/whatsapp/conversations", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppConversations)
	routes.HandleFunc("/notify/system/whatsapp/conversations/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppConversationByPath)
	routes.HandleFunc("/notify/system/whatsapp/templates", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppTemplates)
	routes.HandleFunc("/notify/system/whatsapp/templates/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppTemplateByPath)
	routes.HandleFunc("/notify/system/whatsapp/outreach", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppOutreach)
	routes.HandleFunc("/notify/system/voice/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemVoice)
	routes.HandleFunc("/notify/system/sms-templates", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemSMSTemplates)
	routes.HandleFunc("/notify/system/sms-templates/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemSMSTemplateByPath)
	routes.HandleFunc("/notify/system/campaigns", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemCampaigns)
	routes.HandleFunc("/notify/system/campaigns/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemCampaignByPath)
	routes.HandleFunc("/notify/system/whatsapp/media/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemWhatsAppMedia)
	routes.HandleFunc("/notify/system/whatsapp/canned-replies", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemCannedReplies)
	routes.HandleFunc("/notify/system/whatsapp/canned-replies/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemCannedReplyByPath)
	routes.HandleFunc("/notify/whatsapp/settings", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.whatsAppSettings)
	routes.HandleFunc("/notify/whatsapp/settings/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.whatsAppSettingsByPath)
	routes.HandleFunc("/notify/whatsapp/create-template", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), hiddenFromNoAccessCallers(h.createWhatsAppTemplate))
	routes.HandleFunc("/notify/whatsapp/get-all-templates", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), hiddenFromNoAccessCallers(h.getAllWhatsAppTemplates))
	routes.HandleFunc("/notify/whatsapp/send-other-template", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.messaging"), h.sendOtherTemplate)
	routes.HandleFunc("/notify/whatsapp/send-job-instruction", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.messaging"), h.sendJobInstruction)
	routes.HandleFunc("/notify/whatsapp/send-message", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.messaging"), h.sendWhatsAppTextMessage)
	routes.HandleFunc("/notify/whatsapp/send-message-with-media", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.sendWhatsAppMediaMessage)
	routes.HandleFunc("/notify/whatsapp/conversations", []httpx.Audience{httpx.Tenant, httpx.Service}, httpx.On("tenant.messaging"), h.listWhatsAppConversations)
	routes.HandleFunc("/notify/whatsapp/conversations/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.whatsAppConversationByPath)
	routes.HandleFunc("/notify/devices", []httpx.Audience{httpx.Tenant, httpx.Installer}, httpx.SignedIn(), h.pushDevicesRoute)
	routes.HandleFunc("/notify/preferences", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.notificationPreferences)
	routes.HandleFunc("/notify/system/dead-letters", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemDeadLetters)
	routes.HandleFunc("/notify/system/dead-letters/", []httpx.Audience{httpx.Admin}, httpx.On("admin.messaging"), h.systemDeadLetterByPath)
	routes.HandleFunc("/notify/delivery-log", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.listDeliveryLog)
	routes.HandleFunc("/notify/campaigns", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.campaigns)
	routes.HandleFunc("/notify/campaigns/", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.campaignByPath)
	routes.HandleFunc("/notify/campaigns/suppressions", []httpx.Audience{httpx.Tenant}, httpx.On("tenant.messaging"), h.campaignSuppressions)
	routes.HandleFunc("/notify/whatsapp/webhook", []httpx.Audience{httpx.Public}, httpx.None(), h.whatsAppWebhook)
	routes.HandleFunc("/notify/sms/webhook", []httpx.Audience{httpx.Public}, httpx.None(), h.smsWebhook)
	routes.HandleFunc("/health", []httpx.Audience{httpx.Public}, httpx.None(), h.health)
}

func (h *Handler) health(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteSuccess(w, http.StatusOK, "ok", map[string]any{"service": "notification"})
}

func authenticatedTenantID(r *http.Request) (string, bool) {
	tenantID := strings.TrimSpace(httpx.TenantIDFromRequest(r))
	if tenantID == "" {
		return "", false
	}
	return tenantID, true
}

func authenticatedDispatcherTenantID(r *http.Request) (string, int, bool) {
	claims, ok := httpx.ClaimsFromRequest(r)
	if !ok || claims == nil || strings.TrimSpace(claims.TenantID) == "" {
		return "", http.StatusUnauthorized, false
	}
	if !isDispatcherCapableRole(claims.Role) {
		return "", http.StatusForbidden, false
	}
	return strings.TrimSpace(claims.TenantID), http.StatusOK, true
}

func callerHasNoTenantAccess(r *http.Request) bool {
	claims, ok := httpx.ClaimsFromRequest(r)
	return ok && hasNoTenantAccess(claims)
}

func hasNoTenantAccess(claims *httpx.AuthClaims) bool {
	return claims != nil && claims.Service == "" && identity.NoTenantAccess(claims.Role, claims.OrganizationType)
}

func hiddenFromNoAccessCallers(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if callerHasNoTenantAccess(r) {
			httpx.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

func isDispatcherCapableRole(role string) bool {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case "DISPATCHER", "OPERATIONS_MANAGER", "PLATFORM_ADMIN", "ENTERPRISE_ADMIN":
		return true
	default:
		return false
	}
}

func notificationAuthMessage(status int) string {
	if status == http.StatusForbidden {
		return "dispatcher role required"
	}
	return "authentication required"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
