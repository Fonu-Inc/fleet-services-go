package identity

import (
	"slices"
	"testing"
)

func TestEveryRoleHasABundleInItsOwnPortal(t *testing.T) {
	for _, role := range []string{"SUPER_ADMIN", "SYSTEM_ADMIN", "PLATFORM_ADMIN", "GOVERNANCE_OFFICER", "INSTALLER", "ENTERPRISE_ADMIN", "FLEET_ADMIN",
		"AGGREGATOR_ADMIN", "OWNER_OPERATOR", "OPERATIONS_MANAGER", "DISPATCHER", "FINANCE_VIEWER"} {
		if _, ok := predefinedRoles[role]; !ok {
			t.Fatalf("no bundle for %s", role)
		}
	}
	if !slices.Contains(RolePermissions("DISPATCHER", "t1"), "tenant.dispatch.manage") {
		t.Fatal("expected a dispatcher to manage dispatch")
	}
	for _, held := range RolePermissions("OWNER_OPERATOR", "t1") {
		if slices.Contains([]string{"tenant.dispatch.read", "tenant.drivers.read", "tenant.waybills.read", "tenant.aggregator.read"}, held) {
			t.Fatalf("an owner operator has no jobs or drivers, but holds %s", held)
		}
	}
	if !slices.Contains(RolePermissions("OWNER_OPERATOR", "t1"), "tenant.vehicles.manage") {
		t.Fatal("expected an owner operator to manage their vehicles")
	}
	if RolePermissions("PLATFORM_ADMIN", "t1") != nil {
		t.Fatal("a system role inside a tenant must hold nothing")
	}
	if predefinedRoles["INSTALLER"].Portal != PortalInstaller {
		t.Fatal("expected the installer bundle in the installer portal")
	}
}
