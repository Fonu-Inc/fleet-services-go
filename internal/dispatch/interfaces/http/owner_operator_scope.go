package dispatchhttp

import (
	"net/http"
	"strings"

	httpx "github.com/truckmoov/services-go/pkg/http"
)

const ownerOperatorRole = "OWNER_OPERATOR"

// notForOwnerOperators hides dispatch from owner operators: they have no jobs
// and no drivers, so to them no dispatch route exists.
func notForOwnerOperators(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if claims, ok := httpx.ClaimsFromRequest(r); ok && claims != nil && claims.Service == "" &&
			strings.EqualFold(strings.TrimSpace(claims.Role), ownerOperatorRole) {
			httpx.NotFound(w, r)
			return
		}
		next(w, r)
	}
}
