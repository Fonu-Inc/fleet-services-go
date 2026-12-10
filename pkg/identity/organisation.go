package identity

import "strings"

// OwnerOperatorLedOrganisation is whether an OWNER_OPERATOR in this kind of
// organisation is its own administrator: an owner-operator business, or a
// fleet provider (whose FLEET_ADMIN was folded into OWNER_OPERATOR). Anywhere
// else, or when the type is unknown, the role belongs to an operator brought in.
func OwnerOperatorLedOrganisation(organizationType string) bool {
	switch strings.TrimSpace(organizationType) {
	case "owner_operator", "fleet_provider":
		return true
	default:
		return false
	}
}
