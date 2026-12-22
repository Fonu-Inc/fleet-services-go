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

	"github.com/truckmoov/services-go/internal/tracking/application"
	"github.com/truckmoov/services-go/pkg/identity"
)

// AuthUsageEventClient writes server cost rows to auth's platform cost log.
type AuthUsageEventClient struct {
	authURL string
	caller  *identity.Caller
	client  *http.Client
}

func NewAuthUsageEventClient(authURL string, caller *identity.Caller) *AuthUsageEventClient {
	return &AuthUsageEventClient{
		authURL: strings.TrimRight(strings.TrimSpace(authURL), "/"),
		caller:  caller,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *AuthUsageEventClient) RecordServersUsage(ctx context.Context, event application.ServersUsageEvent) error {
	body, err := json.Marshal(map[string]any{
		"kind":       "servers",
		"provider":   "contabo",
		"occurredAt": event.OccurredAt.UTC().Format(time.RFC3339),
		"actorType":  "job",
		"actorId":    "servers-usage",
		"reasonCode": "daily_positions",
		"units":      event.Units,
		"unitName":   "positions",
		"sourceId":   event.SourceID,
		"details":    event.Details,
	})
	if err != nil {
		return fmt.Errorf("build usage event: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.authURL+"/auth/internal/usage/events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if !c.caller.Authorize(req, "auth", identity.ActingFor{TenantID: event.TenantID}) {
		return errors.New("cannot identify this service to auth")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return &statusError{callee: "auth", status: resp.StatusCode}
	}
	return nil
}
