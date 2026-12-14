package httpx

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/truckmoov/services-go/pkg/identity"
)

type AuthClaims struct {
	Subject  string
	Email    string
	Role     string
	TenantID string
	Portal   identity.Portal
	Expires  time.Time
	// Service is set only on a service call.
	Service string
	// Permissions, OrganizationType and Features come from auth and are empty when auth could not be asked.
	Permissions      []string
	OrganizationType string
	Features         []string
}

// HasFeature is false for a flag nobody could read.
func (c *AuthClaims) HasFeature(key string) bool {
	return slices.Contains(c.Features, key)
}

type authClaimsContextKey struct{}

func setClaims(ctx context.Context, claims *AuthClaims) context.Context {
	if claims != nil {
		noteAlertTenant(ctx, claims.TenantID)
	}
	return context.WithValue(ctx, authClaimsContextKey{}, claims)
}

// WithAuthContext attaches claims for a valid token and passes every request on;
// the route guard decides what an anonymous caller may reach.
func WithAuthContext(next http.Handler, verifier *identity.UserTokenVerifier) http.Handler {
	if verifier == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claims, ok := resolveAuthClaims(r.Header.Get("Authorization"), verifier); ok {
			r = r.WithContext(setClaims(r.Context(), claims))
		}
		next.ServeHTTP(w, r)
	})
}

func ClaimsFromRequest(r *http.Request) (*AuthClaims, bool) {
	if r == nil {
		return nil, false
	}
	return ClaimsFromContext(r.Context())
}

func ClaimsFromContext(ctx context.Context) (*AuthClaims, bool) {
	if ctx == nil {
		return nil, false
	}
	claims, ok := ctx.Value(authClaimsContextKey{}).(*AuthClaims)
	return claims, ok && claims != nil
}

func TenantIDFromRequest(r *http.Request) string {
	if claims, ok := ClaimsFromRequest(r); ok {
		return claims.TenantID
	}
	return ""
}

func ParseToken(token string, verifier *identity.UserTokenVerifier) (*AuthClaims, bool) {
	if verifier == nil {
		return nil, false
	}
	return resolveAuthClaims("Bearer "+token, verifier)
}

func resolveAuthClaims(authorizationHeader string, verifier *identity.UserTokenVerifier) (*AuthClaims, bool) {
	fields := strings.Fields(strings.TrimSpace(authorizationHeader))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return nil, false
	}
	claims, err := verifier.Verify(fields[1])
	if err != nil {
		return nil, false
	}
	return &AuthClaims{
		Subject:  claims.Subject,
		Email:    claims.Email,
		Role:     claims.Role,
		TenantID: claims.TenantID,
		Portal:   claims.Portal,
		Expires:  claims.Expires,
	}, true
}

func writeUnauthorized(w http.ResponseWriter, message string) {
	WriteError(w, http.StatusUnauthorized, message)
}
