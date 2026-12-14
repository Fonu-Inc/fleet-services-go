package identity

import "strings"

const ownerOperatorRole = "OWNER_OPERATOR"

func OwnerOperatorLedOrganisation(organizationType string) bool {
	return strings.TrimSpace(organizationType) == "owner_operator"
}

func knownOrganisationType(organizationType string) bool {
	switch strings.TrimSpace(organizationType) {
	case "owner_operator", "enterprise":
		return true
	default:
		return false
	}
}

// NoTenantAccess refuses anyone in an organisation of unknown type, and an
// owner operator anywhere but an owner-operator organisation. An empty type
// counts as unknown for an owner operator, so missing data never widens access.
func NoTenantAccess(role, organizationType string) bool {
	if strings.EqualFold(strings.TrimSpace(role), ownerOperatorRole) {
		return !OwnerOperatorLedOrganisation(organizationType)
	}
	organizationType = strings.TrimSpace(organizationType)
	return organizationType != "" && !knownOrganisationType(organizationType)
}
