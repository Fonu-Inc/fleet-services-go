package identity

import "strings"

// featureGatedResources are the tenant resources that belong to a feature
// flag, mirroring FEATURE_CATALOG in services-ts libs/shared/access/src/features.ts.
var featureGatedResources = map[string]bool{
	"vehicles": true, "tracking": true, "geofences": true, "alerts": true, "devices": true,
	"sims": true, "bundles": true, "wallet": true, "invoicing": true, "maintenance": true,
	"reports": true, "documents": true, "support": true, "activity": true, "messaging": true,
	"mailbox": true, "upgrades": true, "dispatch": true, "profile_dispatch": true, "drivers": true,
	"roles": true, "fuel": true, "financials": true, "aggregator": true,
}

// IsFeatureGated reports whether a tenant permission only works while its feature is on.
func IsFeatureGated(permission string) bool {
	rest, ok := strings.CutPrefix(permission, "tenant.")
	if !ok {
		return false
	}
	resource, _, _ := strings.Cut(rest, ".")
	return featureGatedResources[resource]
}
