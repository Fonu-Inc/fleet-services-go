// Package identity defines who is calling: which portal a user signed in
// through, and which service a service call comes from. It mirrors
// @shared/identity in the TypeScript services; shared token fixtures keep them in step.
package identity

const SystemTenantID = "system"

// Portal is the front end a user signed in through; a token acts only inside its own.
type Portal string

const (
	PortalAdmin     Portal = "admin"
	PortalTenant    Portal = "tenant"
	PortalInstaller Portal = "installer"
)

const (
	RoleInstaller     = "INSTALLER"
	RoleDevicePartner = "DEVICE_PARTNER"
)

var systemRoles = map[string]bool{
	"SUPER_ADMIN":        true,
	"SYSTEM_ADMIN":       true,
	"PLATFORM_ADMIN":     true,
	"GOVERNANCE_OFFICER": true,
}

func IsSystemRole(role string) bool {
	return systemRoles[role]
}

// IsPlatformActor needs both halves: a system role inside a customer tenant is not platform staff.
func IsPlatformActor(role, tenantID string) bool {
	return tenantID == SystemTenantID && IsSystemRole(role)
}

func isInstallerActor(role, tenantID string) bool {
	return tenantID == SystemTenantID && (role == RoleInstaller || role == RoleDevicePartner)
}

func PortalFor(role, tenantID string) Portal {
	switch {
	case IsPlatformActor(role, tenantID):
		return PortalAdmin
	case isInstallerActor(role, tenantID):
		return PortalInstaller
	default:
		return PortalTenant
	}
}

func (p Portal) valid() bool {
	return p == PortalAdmin || p == PortalTenant || p == PortalInstaller
}
