package httpx

import (
	"net/http"

	"github.com/truckmoov/services-go/pkg/identity"
)

// WithCurrentAccess checks a signed-in user against their account as it is
// now. A suspended or deleted account, or one its organisation gives no access
// (identity.NoTenantAccess), loses its claims, so the request is treated as
// carrying no valid token. When auth answers from a wrong route
// the request gets 503. When auth cannot be asked, the
// verified token stands, rather than refusing everyone while auth is down.
func WithCurrentAccess(next http.Handler, client *identity.AccessClient) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := ClaimsFromRequest(r)
		if !ok || claims == nil || claims.Service != "" || client == nil {
			next.ServeHTTP(w, r)
			return
		}
		access, lookup := client.Get(r.Context(), claims.Subject)
		if lookup == identity.AccessUnavailable {
			WriteError(w, http.StatusServiceUnavailable, "access check unavailable")
			return
		}
		switch {
		case lookup == identity.AccessNoUser, lookup == identity.AccessFound && !access.Active:
			r = r.WithContext(setClaims(r.Context(), (*AuthClaims)(nil)))
		case lookup == identity.AccessFound && noTenantAccess(claims, access.OrganizationType):
			r = r.WithContext(setClaims(r.Context(), (*AuthClaims)(nil)))
		case lookup == identity.AccessFound:
			current := *claims
			current.Permissions = access.Permissions
			current.OrganizationType = access.OrganizationType
			r = r.WithContext(setClaims(r.Context(), &current))
		case noTenantAccess(claims, ""):
			r = r.WithContext(setClaims(r.Context(), (*AuthClaims)(nil)))
		}
		next.ServeHTTP(w, r)
	})
}

// noTenantAccess judges an unknown organisation (auth not asked) as unknown,
// which refuses an owner operator.
func noTenantAccess(claims *AuthClaims, organizationType string) bool {
	return identity.PortalFor(claims.Role, claims.TenantID) == identity.PortalTenant && identity.NoTenantAccess(claims.Role, organizationType)
}
