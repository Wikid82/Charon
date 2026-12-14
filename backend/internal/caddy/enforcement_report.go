package caddy

import "slices"

// Reasons a security module that is switched on is not applied to every eligible host. The security status reports
// them so the admin can see the applied state.
const (
	// ReasonNoRuleset means the WAF is on and no ruleset exists.
	ReasonNoRuleset = "no_ruleset"
	// ReasonRulesetNotSelected means rulesets exist, but none is chosen for the host.
	ReasonRulesetNotSelected = "ruleset_not_selected"
	// ReasonRulesetUnavailable means the chosen ruleset has rules but no file on disk.
	ReasonRulesetUnavailable = "ruleset_unavailable"
	// ReasonRulesetEmpty means the chosen ruleset has no rules, or every ruleset has none.
	ReasonRulesetEmpty = "ruleset_empty"
	// ReasonThresholdsUnset means the rate limit is on without a request count or a window.
	ReasonThresholdsUnset = "thresholds_unset"
	// ReasonGeoIPUnavailable means a country list is in use but no GeoIP database is loaded, so the list cannot match.
	ReasonGeoIPUnavailable = "geoip_unavailable"
	// ReasonForwardAuthNotReady means a sign-in gateway host was generated while the gateway prerequisites are unmet
	// (cookie domain, public URL or a single-container deployment), so the host fails closed with a 503.
	ReasonForwardAuthNotReady = "forward_auth_not_ready"
	// ReasonForwardAuthNoSelfHop means the gateway host was generated without the self-hop secret, so Charon cannot
	// verify the request and the host fails closed with a 503.
	ReasonForwardAuthNoSelfHop = "forward_auth_no_self_hop"
	// ReasonBasicAuthUnusable means a host has the password prompt on but no usable stored credentials, so it fails
	// closed with a 503 instead of prompting.
	ReasonBasicAuthUnusable = "basic_auth_unusable"
)

// ModuleEnforcement counts the hosts one security module applies to.
type ModuleEnforcement struct {
	// Eligible is the number of enabled hosts the module applies to.
	Eligible int
	// Protected is the number of eligible hosts that got the module's handler.
	Protected int
	// Reason explains the first eligible host that did not get the handler. It is empty when none was left out.
	Reason string
}

// Enforced reports whether every eligible host got the handler. It is false when no host is eligible.
func (m ModuleEnforcement) Enforced() bool {
	return m.Eligible > 0 && m.Protected == m.Eligible
}

// record counts one eligible host. A host without the handler keeps the first reason recorded.
func (m *ModuleEnforcement) record(hasHandler bool, reason string) {
	m.Eligible++
	if hasHandler {
		m.Protected++
		return
	}
	if m.Reason == "" {
		m.Reason = reason
	}
}

// EnforcementReport describes what GenerateConfig built for the security modules. It is stamped with the flags it was
// generated for, so a reader can tell whether it still matches the current module state.
type EnforcementReport struct {
	WAFOn       bool
	RateLimitOn bool
	// ACLOn is the access control state the config was generated for.
	ACLOn bool
	WAF   ModuleEnforcement
	// RateLimit is the rate limit's enforcement across the eligible hosts.
	RateLimit ModuleEnforcement
	// ForwardAuth is the sign-in gateway check's coverage across the hosts that enabled it. A host that could not get
	// the check is counted as eligible but not protected.
	ForwardAuth ModuleEnforcement
	// BasicAuth is the password prompt's coverage across the hosts that enabled it. A host with unusable stored
	// credentials is counted as eligible but not protected.
	BasicAuth ModuleEnforcement
	// CountryListsWithoutDatabase names the enabled country lists on enabled hosts that were built without country
	// matching because no GeoIP database was usable. The names are sorted and unique.
	CountryListsWithoutDatabase []string
}

// withSortedName adds name to the sorted, unique names and returns the result. A name already present is not added
// again.
func withSortedName(names []string, name string) []string {
	i, found := slices.BinarySearch(names, name)
	if found {
		return names
	}
	return slices.Insert(names, i, name)
}
