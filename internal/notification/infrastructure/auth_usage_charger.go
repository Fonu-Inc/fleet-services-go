package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/pkg/identity"
)

const chargeRequestTimeout = 5 * time.Second

var ErrChargerNotConfigured = errors.New("usage charger is not configured")

type AuthUsageCharger struct {
	baseURL    string
	caller     *identity.Caller
	httpClient *http.Client
	now        func() time.Time
}

func NewAuthUsageCharger(baseURL string, caller *identity.Caller, httpClient *http.Client) *AuthUsageCharger {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: chargeRequestTimeout}
	}
	return &AuthUsageCharger{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		caller:     caller,
		httpClient: httpClient,
		now:        time.Now,
	}
}

func (c *AuthUsageCharger) Charge(ctx context.Context, charge application.UsageCharge) error {
	if c.baseURL == "" || c.caller == nil {
		return ErrChargerNotConfigured
	}

	body, err := json.Marshal(map[string]any{
		"channel":   charge.Channel,
		"quantity":  charge.Quantity,
		"reason":    charge.Reason,
		"reference": charge.Reference,
	})
	if err != nil {
		return fmt.Errorf("build charge request: %w", err)
	}

	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.baseURL+"/auth/internal/usage/charge", bytes.NewReader(body),
	)
	if err != nil {
		return fmt.Errorf("build charge request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	if !c.caller.Authorize(req, "auth", identity.ActingFor{TenantID: charge.TenantID, LegacyRole: "DISPATCHER"}) {
		return ErrChargerNotConfigured
	}

	response, err := c.httpClient.Do(req)
	if err != nil {
		// Fail closed: letting the send through would spend money nobody recorded.
		return fmt.Errorf("charge wallet: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	switch response.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return nil
	case http.StatusPaymentRequired:
		return application.ErrInsufficientFunds
	case http.StatusForbidden:
		return application.ErrChannelDisabled
	default:
		return fmt.Errorf("charge wallet: auth returned %d", response.StatusCode)
	}
}
