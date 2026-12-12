package identity

import "strings"

const ownerOperatorRole = "OWNER_OPERATOR"

// OwnerOperatorLedOrganisation is whether an OWNER_OPERATOR in this kind of
// organisation is its own owner: only an owner-operator organisation.
func OwnerOperatorLedOrganisation(organizationType string) bool {
	return strings.TrimSpace(organizationType) == "owner_operator"
}

// KnownOrganisationType is whether the type is one of the only two there are.
func KnownOrganisationType(organizationType string) bool {
	switch strings.TrimSpace(organizationType) {
	case "owner_operator", "enterprise":
		return true
	default:
		return false
	}
}

// NoTenantAccess is whether a tenant user gets nothing: anyone in an
// organisation of an unknown type, and an owner operator anywhere but their own
// owner-operator organisation. An empty type is unknown, which refuses an owner
// operator rather than widening their access.
func NoTenantAccess(role, organizationType string) bool {
	if strings.EqualFold(strings.TrimSpace(role), ownerOperatorRole) {
		return !OwnerOperatorLedOrganisation(organizationType)
	}
	organizationType = strings.TrimSpace(organizationType)
	return organizationType != "" && !KnownOrganisationType(organizationType)
}
