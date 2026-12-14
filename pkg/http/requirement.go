package httpx

import (
	"net/http"
	"slices"

	"github.com/truckmoov/services-go/pkg/identity"
)

// Requirement is what a user must hold; services are admitted by audience instead.
type Requirement struct {
	resource string
	exact    []string
	signedIn bool
	open     bool
	features []string
}

// On needs the resource's read permission for GET and HEAD, its manage one otherwise.
func On(resource string) Requirement { return Requirement{resource: resource} }

func Needs(permissions ...string) Requirement { return Requirement{exact: permissions} }

func SignedIn() Requirement { return Requirement{signedIn: true} }

// None is for routes serving only the public or services.
func None() Requirement { return Requirement{open: true} }

// Feature is refused even while permissions only log.
func (q Requirement) Feature(key string) Requirement {
	q.features = append(slices.Clone(q.features), key)
	return q
}

func (q Requirement) needed(method string) []string {
	switch {
	case q.signedIn, q.open:
		return nil
	case len(q.exact) > 0:
		return q.exact
	case method == http.MethodGet || method == http.MethodHead:
		return []string{q.resource + ".read"}
	default:
		return []string{q.resource + ".manage"}
	}
}

func (q Requirement) declared() bool {
	return q.signedIn || q.resource != "" || len(q.exact) > 0
}

// permitted falls back to the role bundle when auth could not be asked, less
// anything feature-gated for a tenant user, whose features are then unknown.
func permitted(claims *AuthClaims, q Requirement, method string) bool {
	held := claims.Permissions
	if held == nil {
		held = identity.RolePermissions(claims.Role, claims.TenantID)
		if claims.Portal == identity.PortalTenant && claims.Features == nil {
			held = slices.DeleteFunc(slices.Clone(held), identity.IsFeatureGated)
		}
	}
	for _, permission := range q.needed(method) {
		if !slices.Contains(held, permission) {
			return false
		}
	}
	return true
}

func featuresOn(claims *AuthClaims, q Requirement) bool {
	for _, key := range q.features {
		if !claims.HasFeature(key) {
			return false
		}
	}
	return true
}
