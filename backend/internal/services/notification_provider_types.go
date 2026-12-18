package services

import (
	"sort"
	"strings"
)

// providerTypeSpec is Charon's policy for one provider type. The table below is the single source of
// truth for the allowlist, JSON-template support, credential handling and dispatch feature flags.
type providerTypeSpec struct {
	JSONTemplates bool   // dispatched through the JSON-template notify path
	HasToken      bool   // carries a sealed credential in token/token_enc (true for webpush: server-generated VAPID key)
	FlagKey       string // feature flag gating dispatch; "" means always dispatchable (discord)
	FlagDefault   bool   // value used when the flag has no stored setting
}

// notificationProviderTypes lists every provider type Charon accepts.
var notificationProviderTypes = map[string]providerTypeSpec{
	"discord":  {JSONTemplates: true, FlagKey: "", FlagDefault: true},
	"email":    {FlagKey: FlagEmailServiceEnabled, FlagDefault: false},
	"gotify":   {JSONTemplates: true, HasToken: true, FlagKey: FlagGotifyServiceEnabled, FlagDefault: true},
	"webhook":  {JSONTemplates: true, FlagKey: FlagWebhookServiceEnabled, FlagDefault: true},
	"telegram": {JSONTemplates: true, HasToken: true, FlagKey: FlagTelegramServiceEnabled, FlagDefault: true},
	"slack":    {JSONTemplates: true, HasToken: true, FlagKey: FlagSlackServiceEnabled, FlagDefault: true},
	"pushover": {JSONTemplates: true, HasToken: true, FlagKey: FlagPushoverServiceEnabled, FlagDefault: true},
	"ntfy":     {JSONTemplates: true, HasToken: true, FlagKey: FlagNtfyServiceEnabled, FlagDefault: true},
	"webpush":  {JSONTemplates: true, HasToken: true, FlagKey: FlagWebPushServiceEnabled, FlagDefault: true},
	"pinglet":  {JSONTemplates: true, HasToken: true, FlagKey: FlagPingletServiceEnabled, FlagDefault: true},
}

// legacyJSONTemplateAliases are type names accepted by supportsJSONTemplates but not by the allowlist.
// "generic" predates the allowlist and is still asserted by notification_service_json_test.go.
var legacyJSONTemplateAliases = map[string]bool{"generic": true}

// normalizeProviderType is the form every lookup uses: lower-cased and trimmed.
func normalizeProviderType(providerType string) string {
	return strings.ToLower(strings.TrimSpace(providerType))
}

// lookupProviderType returns the policy for a provider type. Lookups lower-case and trim their input,
// so "Gotify" and " ntfy " resolve like "gotify" and "ntfy". Before this table existed, the token check
// was case-sensitive; every existing caller already passes a normalized type, so no response changes.
func lookupProviderType(providerType string) (providerTypeSpec, bool) {
	spec, ok := notificationProviderTypes[normalizeProviderType(providerType)]
	return spec, ok
}

// SupportedNotificationProviderTypes returns the allowlisted provider types, sorted.
func SupportedNotificationProviderTypes() []string {
	types := make([]string, 0, len(notificationProviderTypes))
	for providerType := range notificationProviderTypes {
		types = append(types, providerType)
	}
	sort.Strings(types)
	return types
}
