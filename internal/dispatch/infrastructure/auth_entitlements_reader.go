package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/identity"
)

type AuthEntitlementsReader struct {
	baseURL    string
	caller     *identity.Caller
	httpClient *http.Client
	now        func() time.Time
}

func NewAuthEntitlementsReader(baseURL string, caller *identity.Caller, client *http.Client) *AuthEntitlementsReader {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &AuthEntitlementsReader{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		caller:     caller,
		httpClient: client,
		now:        time.Now,
	}
}

type entitlementsResponse struct {
	Data *struct {
		Quotas struct {
			ActiveJobs json.RawMessage `json:"active_jobs"`
		} `json:"quotas"`
	} `json:"data"`
}

func (r *AuthEntitlementsReader) MaxActiveJobs(ctx context.Context, tenantID string) (*int, error) {
	if r.baseURL == "" {
		return nil, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.baseURL+"/auth/internal/usage/entitlements", nil)
	if err != nil {
		return nil, fmt.Errorf("build entitlements request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	r.caller.Authorize(req, "auth", identity.ActingFor{TenantID: tenantID, LegacyRole: "ENTERPRISE_ADMIN"})

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, nil //nolint:nilerr // Unreachable auth must not block an accept; caller treats nil as no cap.
	}
	defer func() { _ = resp.Body.Close() }()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil
	}

	var envelope entitlementsResponse
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, nil
	}
	if envelope.Data == nil || len(envelope.Data.Quotas.ActiveJobs) == 0 {
		return nil, nil
	}

	raw := strings.TrimSpace(string(envelope.Data.Quotas.ActiveJobs))
	if raw == "" || raw == "null" || raw == `"unlimited"` {
		return nil, nil
	}

	var max int
	if err := json.Unmarshal(envelope.Data.Quotas.ActiveJobs, &max); err != nil {
		return nil, nil
	}
	return &max, nil
}
