package httpx

import (
	"net/http"

	"github.com/truckmoov/services-go/pkg/identity"
)

// WithCurrentAccess drops the claims of a suspended or deleted account, answers
// 404 to a user whose organisation gives no access, and 503 when something
// other than auth answers. When auth cannot be asked the verified token
// stands, rather than refusing everyone while auth is down.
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
		case lookup == identity.AccessFound && noTenantAccess(claims, access.OrganizationType),
			lookup != identity.AccessFound && lookup != identity.AccessNoUser && noTenantAccess(claims, ""):
			WriteError(w, http.StatusNotFound, http.StatusText(http.StatusNotFound))
			return
		case lookup == identity.AccessNoUser, lookup == identity.AccessFound && !access.Active:
			r = r.WithContext(setClaims(r.Context(), (*AuthClaims)(nil)))
		case lookup == identity.AccessFound:
			current := *claims
			current.Permissions = access.Permissions
			current.OrganizationType = access.OrganizationType
			current.Features = access.Features
			r = r.WithContext(setClaims(r.Context(), &current))
		}
		next.ServeHTTP(w, r)
	})
}

func noTenantAccess(claims *AuthClaims, organizationType string) bool {
	return identity.PortalFor(claims.Role, claims.TenantID) == identity.PortalTenant && identity.NoTenantAccess(claims.Role, organizationType)
}
