package httpx

import (
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/pkg/identity"
)

type ServiceRoles map[string]string

// Runs inside WithAuthContext, so a valid service token wins over the legacy token.
func WithServiceCallers(next http.Handler, verifier *identity.ServiceTokenVerifier, roles ServiceRoles) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claims, ok := serviceClaims(r, verifier, roles); ok {
			r = r.WithContext(setClaims(r.Context(), claims))
		}
		next.ServeHTTP(w, r)
	})
}

func serviceClaims(r *http.Request, verifier *identity.ServiceTokenVerifier, roles ServiceRoles) (*AuthClaims, bool) {
	token := r.Header.Get(identity.ServiceTokenHeader)
	tenantID := strings.TrimSpace(r.Header.Get(identity.ActingForTenantHeader))
	if token == "" || tenantID == "" {
		return nil, false
	}
	caller, err := verifier.Verify(token)
	if err != nil {
		return nil, false
	}
	role, allowed := roles[caller.Service]
	if !allowed {
		return nil, false
	}
	return &AuthClaims{
		Subject:  "service:" + caller.Service,
		Email:    caller.Service + "-service@truckmoov.local",
		Role:     role,
		TenantID: tenantID,
		Portal:   identity.PortalFor(role, tenantID),
		Service:  caller.Service,
	}, true
}
