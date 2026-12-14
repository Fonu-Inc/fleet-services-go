package identity

import (
	"net/http"
	"strings"
	"time"
)

type ActingFor struct {
	TenantID   string
	UserID     string
	LegacyRole string
}

type Caller struct {
	self         string
	tokens       *ServiceTokens
	legacySecret []byte
	now          func() time.Time
}

func NewCaller(self string, tokens *ServiceTokens, legacySecret string) *Caller {
	return &Caller{self: self, tokens: tokens, legacySecret: []byte(strings.TrimSpace(legacySecret)), now: time.Now}
}

func (c *Caller) Authorize(req *http.Request, callee string, on ActingFor) bool {
	if c == nil {
		return false
	}
	identified := false
	if token := c.tokens.For(callee); token != "" {
		req.Header.Set(ServiceTokenHeader, token)
		identified = true
	}
	if on.TenantID = strings.TrimSpace(on.TenantID); on.TenantID != "" {
		req.Header.Set(ActingForTenantHeader, on.TenantID)
	}
	if on.UserID = strings.TrimSpace(on.UserID); on.UserID != "" {
		req.Header.Set(ActingForUserHeader, on.UserID)
	}
	if legacy := c.legacyToken(on); legacy != "" {
		req.Header.Set("Authorization", "Bearer "+legacy)
		identified = true
	}
	return identified
}

func (c *Caller) legacyToken(on ActingFor) string {
	if len(c.legacySecret) == 0 || on.LegacyRole == "" || on.TenantID == "" {
		return ""
	}
	return hmacToken(c.legacySecret, map[string]any{
		"sub":      c.self + "-service",
		"email":    c.self + "-service@truckmoov.local",
		"role":     on.LegacyRole,
		"tenantId": on.TenantID,
		"exp":      c.now().Add(5 * time.Minute).Unix(),
	})
}
