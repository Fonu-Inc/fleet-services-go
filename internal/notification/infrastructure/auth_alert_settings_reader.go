package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/truckmoov/services-go/internal/notification/application"
	"github.com/truckmoov/services-go/pkg/identity"
)

const (
	alertSettingsTimeout  = 3 * time.Second
	alertSettingsCacheTTL = 30 * time.Second
)

type cachedAlertSetting struct {
	setting   *application.AlertSetting
	fetchedAt time.Time
}

type alertSettingsPayload struct {
	Data *struct {
		AlertType   string   `json:"alertType"`
		Enabled     bool     `json:"enabled"`
		Channels    []string `json:"channels"`
		Recipients  []string `json:"recipients"`
		MinSeverity string   `json:"minSeverity"`
	} `json:"data"`
}

type AuthAlertSettingsReader struct {
	baseURL    string
	caller     *identity.Caller
	httpClient *http.Client
	now        func() time.Time

	mu    sync.Mutex
	cache map[string]cachedAlertSetting
}

func NewAuthAlertSettingsReader(baseURL string, caller *identity.Caller, httpClient *http.Client) *AuthAlertSettingsReader {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: alertSettingsTimeout}
	}
	return &AuthAlertSettingsReader{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		caller:     caller,
		httpClient: httpClient,
		now:        time.Now,
		cache:      map[string]cachedAlertSetting{},
	}
}

func (r *AuthAlertSettingsReader) ForAlertType(
	ctx context.Context,
	alertType string,
) (*application.AlertSetting, error) {
	// Validated here too: the value reaches a URL path called with a platform-admin token.
	if !application.IsKnownAlertType(alertType) {
		return nil, fmt.Errorf("unknown alert type")
	}

	if r.baseURL == "" || r.caller == nil {
		return nil, fmt.Errorf("alert settings source is not configured")
	}

	if cached, ok := r.fromCache(alertType); ok {
		return cached, nil
	}

	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, r.baseURL+"/auth/internal/usage/alert-settings/"+url.PathEscape(alertType), nil,
	)
	if err != nil {
		return nil, fmt.Errorf("build alert settings request: %w", err)
	}
	r.caller.Authorize(req, "auth", identity.ActingFor{TenantID: identity.SystemTenantID, LegacyRole: "PLATFORM_ADMIN"})

	response, err := r.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read alert settings: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read alert settings: auth returned %d", response.StatusCode)
	}

	var payload alertSettingsPayload
	if decodeErr := json.NewDecoder(response.Body).Decode(&payload); decodeErr != nil {
		return nil, fmt.Errorf("decode alert settings: %w", decodeErr)
	}

	var setting *application.AlertSetting
	if payload.Data != nil {
		setting = &application.AlertSetting{
			AlertType:   payload.Data.AlertType,
			Enabled:     payload.Data.Enabled,
			Channels:    payload.Data.Channels,
			Recipients:  payload.Data.Recipients,
			MinSeverity: payload.Data.MinSeverity,
		}
	}

	r.store(alertType, setting)
	return setting, nil
}

func (r *AuthAlertSettingsReader) fromCache(alertType string) (*application.AlertSetting, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	cached, ok := r.cache[alertType]
	if !ok || r.now().Sub(cached.fetchedAt) >= alertSettingsCacheTTL {
		return nil, false
	}
	return cached.setting, true
}

func (r *AuthAlertSettingsReader) store(alertType string, setting *application.AlertSetting) {
	if !application.IsKnownAlertType(alertType) {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[alertType] = cachedAlertSetting{setting: setting, fetchedAt: r.now()}
}
