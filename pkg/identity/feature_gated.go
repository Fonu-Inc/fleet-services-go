package identity

import "strings"

// featureGatedResources mirrors FEATURE_CATALOG in services-ts libs/shared/access/src/features.ts.
var featureGatedResources = map[string]bool{
	"vehicles": true, "tracking": true, "geofences": true, "alerts": true, "devices": true,
	"sims": true, "bundles": true, "wallet": true, "invoicing": true, "maintenance": true,
	"reports": true, "documents": true, "support": true, "activity": true, "messaging": true,
	"mailbox": true, "upgrades": true, "dispatch": true, "profile_dispatch": true, "drivers": true,
	"roles": true, "fuel": true, "financials": true, "aggregator": true,
}

func IsFeatureGated(permission string) bool {
	rest, ok := strings.CutPrefix(permission, "tenant.")
	if !ok {
		return false
	}
	resource, _, _ := strings.Cut(rest, ".")
	return featureGatedResources[resource]
}
