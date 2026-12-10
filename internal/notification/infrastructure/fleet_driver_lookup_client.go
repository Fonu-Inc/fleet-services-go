package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/pkg/identity"
)

var _ application.DriverLookup = (*FleetDriverLookupClient)(nil)

// FleetDriverLookupClient asks fleet which drivers, in any tenant, list a
// phone number. It acts for the platform, since the question crosses tenants.
type FleetDriverLookupClient struct {
	baseURL    string
	caller     *identity.Caller
	httpClient *http.Client
}

func NewFleetDriverLookupClient(baseURL string, caller *identity.Caller, client *http.Client) *FleetDriverLookupClient {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &FleetDriverLookupClient{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), caller: caller, httpClient: client}
}

func (c *FleetDriverLookupClient) DriversByPhone(ctx context.Context, phone string) ([]application.LinkedDriver, error) {
	if c.baseURL == "" {
		return nil, fmt.Errorf("fleet service url is not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/fleet/internal/drivers/by-phone?phone="+url.QueryEscape(phone), nil)
	if err != nil {
		return nil, fmt.Errorf("build driver lookup request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	c.caller.Authorize(req, "fleet", identity.ActingFor{TenantID: identity.SystemTenantID, LegacyRole: "PLATFORM_ADMIN"})
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call fleet service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fleet service returned %d", resp.StatusCode)
	}
	var payload struct {
		Data struct {
			Items []struct {
				DriverID string `json:"driverId"`
				Name     string `json:"name"`
				TenantID string `json:"tenantId"`
				Status   string `json:"status"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode driver lookup: %w", err)
	}
	drivers := make([]application.LinkedDriver, 0, len(payload.Data.Items))
	for _, item := range payload.Data.Items {
		drivers = append(drivers, application.LinkedDriver{DriverID: item.DriverID, Name: item.Name, TenantID: item.TenantID, Status: item.Status})
	}
	return drivers, nil
}

var _ application.DriverContactLookup = (*FleetDriverLookupClient)(nil)

// DriverContact reads how one driver of a tenant can be reached. A driver fleet
// does not know is not found, not an error.
func (c *FleetDriverLookupClient) DriverContact(ctx context.Context, tenantID, driverID string) (application.DriverContact, bool, error) {
	if c.baseURL == "" {
		return application.DriverContact{}, false, fmt.Errorf("fleet service url is not configured")
	}
	endpoint := c.baseURL + "/fleet/internal/tenants/" + url.PathEscape(tenantID) + "/drivers/" + url.PathEscape(driverID) + "/contact"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return application.DriverContact{}, false, fmt.Errorf("build driver contact request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	c.caller.Authorize(req, "fleet", identity.ActingFor{TenantID: identity.SystemTenantID, LegacyRole: "PLATFORM_ADMIN"})
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return application.DriverContact{}, false, fmt.Errorf("call fleet service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode == http.StatusNotFound {
		return application.DriverContact{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return application.DriverContact{}, false, fmt.Errorf("fleet service returned %d", resp.StatusCode)
	}
	var payload struct {
		Data struct {
			Phone            *string `json:"phone"`
			Email            *string `json:"email"`
			WhatsAppNumber   *string `json:"whatsappNumber"`
			SMSNumber        *string `json:"smsNumber"`
			PreferredChannel *string `json:"preferredChannel"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return application.DriverContact{}, false, fmt.Errorf("decode driver contact: %w", err)
	}
	return application.DriverContact{
		Phone:            trimmedOrEmpty(payload.Data.Phone),
		Email:            trimmedOrEmpty(payload.Data.Email),
		WhatsAppNumber:   trimmedOrEmpty(payload.Data.WhatsAppNumber),
		SMSNumber:        trimmedOrEmpty(payload.Data.SMSNumber),
		PreferredChannel: trimmedOrEmpty(payload.Data.PreferredChannel),
	}, true, nil
}

func trimmedOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}
