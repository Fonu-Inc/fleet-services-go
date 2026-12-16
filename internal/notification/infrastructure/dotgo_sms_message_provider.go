package infrastructure

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/internal/notification/domain"
)

var (
	_ application.MessageProvider        = (*DotgoSMSMessageProvider)(nil)
	_ application.TrackedMessageProvider = (*DotgoSMSMessageProvider)(nil)
)

const (
	maxDotgoResponseBytes  = 64 << 10
	defaultDotgoSenderMask = "FONU"
)

type DotgoSMSConfig struct {
	BaseURL       string
	AccountID     string
	APIToken      string
	SenderMask    string
	CallbackURL   string
	WebhookSecret string
}

type DotgoSMSMessageProvider struct {
	config     DotgoSMSConfig
	httpClient *http.Client
	requestID  func() (string, error)
	usage      application.SMSUsagePublisher
	now        func() time.Time
}

func NewDotgoSMSMessageProvider(config DotgoSMSConfig, httpClient *http.Client) *DotgoSMSMessageProvider {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	config.BaseURL = strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	config.AccountID = strings.TrimSpace(config.AccountID)
	config.APIToken = strings.TrimSpace(config.APIToken)
	config.SenderMask = strings.TrimSpace(config.SenderMask)
	if config.SenderMask == "" {
		config.SenderMask = defaultDotgoSenderMask
	}
	return &DotgoSMSMessageProvider{config: config, httpClient: httpClient, requestID: dotgoRequestID, now: time.Now}
}

func (p *DotgoSMSMessageProvider) WithUsagePublisher(usage application.SMSUsagePublisher) *DotgoSMSMessageProvider {
	p.usage = usage
	return p
}

func (p *DotgoSMSMessageProvider) Send(ctx context.Context, tenantID, channel, recipient, content string) (string, error) {
	result, err := p.SendTracked(ctx, tenantID, channel, recipient, content)
	return result.Status, err
}

func (p *DotgoSMSMessageProvider) SendTracked(ctx context.Context, tenantID, channel, recipient, content string) (domain.MessageSendResult, error) {
	failed := domain.MessageSendResult{Status: domain.StatusFailed}
	if trimmed := strings.TrimSpace(channel); trimmed != "" && !strings.EqualFold(trimmed, "sms") {
		return failed, fmt.Errorf("unsupported notification channel: %s", channel)
	}
	if strings.TrimSpace(recipient) == "" || strings.TrimSpace(content) == "" {
		return failed, errors.New("recipient and content are required")
	}
	if missing := p.missingConfig(); len(missing) > 0 {
		return failed, domain.NotConfigured("SMS is not configured: %s", strings.Join(missing, ", "))
	}

	reference, err := p.requestID()
	if err != nil {
		return failed, fmt.Errorf("generate SMS reference: %w", err)
	}
	payload := map[string]any{
		"id":          reference,
		"to":          []string{NormalizeDotgoRecipient(recipient)},
		"body":        content,
		"sender_mask": p.config.SenderMask,
	}
	if callback := dotgoCallbackURL(p.config.CallbackURL, p.config.WebhookSecret); callback != "" {
		payload["callback_url"] = callback
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return failed, fmt.Errorf("marshal SMS request: %w", err)
	}

	endpoint := p.config.BaseURL + "/api/v1/Accounts/" + url.PathEscape(p.config.AccountID) + "/Messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return failed, fmt.Errorf("build SMS request: %w", err)
	}
	// Dotgo expects the account token as issued, not a Bearer token.
	req.Header.Set("Authorization", p.config.APIToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return failed, fmt.Errorf("Dotgo SMS request failed: %w", err) //nolint:staticcheck // stored as the failure reason
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxDotgoResponseBytes))
	parts := domain.SMSParts(content)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		p.recordUsage(ctx, tenantID, recipient, reference, "", parts, domain.SMSOutcomeRejected)
		detail := strings.TrimSpace(string(body))
		if len(detail) > 300 {
			detail = detail[:300]
		}
		return failed, fmt.Errorf("Dotgo SMS failed (%d): %s", resp.StatusCode, detail) //nolint:staticcheck // stored as the failure reason
	}

	responseID := dotgoResponseID(body)
	p.recordUsage(ctx, tenantID, recipient, reference, responseID, parts, domain.SMSOutcomeAccepted)
	return domain.MessageSendResult{
		Status:             domain.StatusSent,
		ProviderMessageID:  reference,
		ProviderResponseID: responseID,
		Parts:              parts,
	}, nil
}

func (p *DotgoSMSMessageProvider) recordUsage(ctx context.Context, tenantID, recipient, reference, responseID string, parts int, outcome string) {
	if p.usage == nil {
		return
	}
	usage := domain.SMSUsageFrom(ctx)
	tenant := strings.TrimSpace(usage.TenantID)
	if tenant == "" {
		tenant = strings.TrimSpace(tenantID)
	}
	purpose := strings.TrimSpace(usage.Purpose)
	if purpose == "" {
		purpose = domain.NotificationTypeGeneric
	}
	err := p.usage.PublishSMSUsage(ctx, domain.SMSUsageRecorded{
		Reference:          reference,
		ProviderResponseID: responseID,
		MessageID:          usage.MessageID,
		TenantID:           tenant,
		Purpose:            purpose,
		SubjectType:        usage.SubjectType,
		SubjectID:          usage.SubjectID,
		Parts:              parts,
		RecipientNetwork:   domain.RecipientNetwork(recipient),
		Outcome:            outcome,
		Retry:              usage.Retry,
		OccurredAt:         p.now().UTC(),
	})
	if err != nil {
		slog.Warn("sms_usage_publish_failed", "reference", reference, "error", err.Error())
	}
}

var dotgoResponseIDKeys = []string{"message_id", "messageId", "msg_id", "sid", "uuid", "id", "reference"}

// Dotgo's success body is undocumented; take the first id-like field at the top level or one level down.
func dotgoResponseID(body []byte) string {
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&decoded) != nil {
		return ""
	}
	if id := idField(decoded); id != "" {
		return id
	}
	if fields, ok := decoded.(map[string]any); ok {
		for _, key := range []string{"data", "message", "messages", "result", "results"} {
			if id := idField(fields[key]); id != "" {
				return id
			}
		}
	}
	return ""
}

func idField(value any) string {
	if list, ok := value.([]any); ok && len(list) > 0 {
		value = list[0]
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range dotgoResponseIDKeys {
		switch typed := fields[key].(type) {
		case string:
			if trimmed := strings.TrimSpace(typed); trimmed != "" {
				return trimmed
			}
		case json.Number:
			return typed.String()
		}
	}
	return ""
}

func (p *DotgoSMSMessageProvider) missingConfig() []string {
	var missing []string
	for _, field := range []struct{ name, value string }{
		{"DOTGO_BASE_URL", p.config.BaseURL},
		{"DOTGO_TRANSACTIONAL_ACCOUNT_ID", p.config.AccountID},
		{"DOTGO_TRANSACTIONAL_API_TOKEN", p.config.APIToken},
	} {
		if field.value == "" {
			missing = append(missing, field.name)
		}
	}
	return missing
}

func dotgoCallbackURL(base, secret string) string {
	base, secret = strings.TrimSpace(base), strings.TrimSpace(secret)
	if base == "" || secret == "" {
		return ""
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	query := parsed.Query()
	query.Set("token", secret)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func dotgoRequestID() (string, error) {
	var builder strings.Builder
	for range 12 {
		digit, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", err
		}
		builder.WriteString(digit.String())
	}
	return builder.String(), nil
}

func NormalizeDotgoRecipient(value string) string {
	return domain.NormalizeSMSRecipient(value)
}
