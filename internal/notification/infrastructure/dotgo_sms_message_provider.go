package infrastructure

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// DotgoSMSMessageProvider sends through the Dotgo transactional account. It is
// a port of auth's dotgo-transactional-sms.provider.ts: same endpoint, header,
// recipient normalisation, sender mask, timeout and receipt callback.
type DotgoSMSMessageProvider struct {
	config     DotgoSMSConfig
	httpClient *http.Client
	requestID  func() (string, error)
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
	return &DotgoSMSMessageProvider{config: config, httpClient: httpClient, requestID: dotgoRequestID}
}

func (p *DotgoSMSMessageProvider) Send(ctx context.Context, tenantID, channel, recipient, content string) (string, error) {
	result, err := p.SendTracked(ctx, tenantID, channel, recipient, content)
	return result.Status, err
}

// SendTracked returns the request id Dotgo echoes on the delivery receipt.
func (p *DotgoSMSMessageProvider) SendTracked(ctx context.Context, _, channel, recipient, content string) (domain.MessageSendResult, error) {
	failed := domain.MessageSendResult{Status: domain.StatusFailed}
	if trimmed := strings.TrimSpace(channel); trimmed != "" && !strings.EqualFold(trimmed, "sms") {
		return failed, fmt.Errorf("unsupported notification channel: %s", channel)
	}
	if strings.TrimSpace(recipient) == "" || strings.TrimSpace(content) == "" {
		return failed, errors.New("recipient and content are required")
	}
	if missing := p.missingConfig(); len(missing) > 0 {
		return failed, fmt.Errorf("SMS is not configured: %s", strings.Join(missing, ", "))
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
		return failed, fmt.Errorf("Dotgo SMS request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxDotgoResponseBytes))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail := strings.TrimSpace(string(body))
		if len(detail) > 300 {
			detail = detail[:300]
		}
		return failed, fmt.Errorf("Dotgo SMS failed (%d): %s", resp.StatusCode, detail)
	}

	return domain.MessageSendResult{Status: domain.StatusSent, ProviderMessageID: reference}, nil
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

// dotgoCallbackURL is built only when both halves are present and the URL is
// absolute http(s). Dotgo does not sign callbacks; the token is the only proof.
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

// dotgoRequestID is 12 random digits; Dotgo wants one unique id per send.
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

// NormalizeDotgoRecipient strips formatting, turns a local Nigerian 0… number
// into 234…, and adds 234 to a bare 10-digit number.
func NormalizeDotgoRecipient(value string) string {
	var digits strings.Builder
	for _, r := range value {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	normalized := digits.String()
	if strings.HasPrefix(normalized, "0") {
		return "234" + normalized[1:]
	}
	if !strings.HasPrefix(normalized, "234") && len(normalized) == 10 {
		return "234" + normalized
	}
	return normalized
}
