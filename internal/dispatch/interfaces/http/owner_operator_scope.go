package dispatchhttp

import (
	"net/http"
	"strings"

	"github.com/truckmoov/services-go/internal/dispatch/application"
	httpx "github.com/truckmoov/services-go/pkg/http"
)

const (
	ownerOperatorRole = "OWNER_OPERATOR"
)

func writeJobNotFound(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusNotFound, application.ErrJobNotFound.Error())
}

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
