package caddy

import "github.com/styxworks/charon/backend/internal/models"

// HostToggles are the per-host switches an import file carries. A nil field is a key the file does not have, so the
// column default applies: an absent block_exploits lands in Block mode. A set field is stored as sent, false included.
// Advanced config is deliberately not part of this struct: the create path that imports use skips the admin-only check,
// so a file must not set it.
type HostToggles struct {
	Enabled              *bool  `json:"enabled,omitempty"`
	HTTP2Support         *bool  `json:"http2_support,omitempty"`
	HSTSEnabled          *bool  `json:"hsts_enabled,omitempty"`
	HSTSSubdomains       *bool  `json:"hsts_subdomains,omitempty"`
	BlockExploits        *bool  `json:"block_exploits,omitempty"`
	BlockExploitsMonitor *bool  `json:"block_exploits_monitor,omitempty"`
	WAFDisabled          *bool  `json:"waf_disabled,omitempty"`
	Application          string `json:"application,omitempty"`
}

// ImportedHost is a converted host ready to create. SentKeys are the JSON keys the file set on purpose, so the column
// default does not replace an exported false (see services.CreateKeepingSent).
type ImportedHost struct {
	Host     models.ProxyHost
	SentKeys []string
}

// applyTo sets the toggles the file carries on host and returns the JSON keys it set. An application the model does not
// know is left unset, so the column default ("none") applies.
func (t HostToggles) applyTo(host *models.ProxyHost) []string {
	var sent []string
	set := func(key string, value *bool, target *bool) {
		if value == nil {
			return
		}
		*target = *value
		sent = append(sent, key)
	}
	set("enabled", t.Enabled, &host.Enabled)
	set("http2_support", t.HTTP2Support, &host.HTTP2Support)
	set("hsts_enabled", t.HSTSEnabled, &host.HSTSEnabled)
	set("hsts_subdomains", t.HSTSSubdomains, &host.HSTSSubdomains)
	set("block_exploits", t.BlockExploits, &host.BlockExploits)
	set("block_exploits_monitor", t.BlockExploitsMonitor, &host.BlockExploitsMonitor)
	set("waf_disabled", t.WAFDisabled, &host.WAFDisabled)
	if models.IsKnownApplication(t.Application) {
		host.Application = t.Application
	}
	return sent
}

// Warnings lists what the preview tells the user about the switches a file turns off or leaves unrecognised. Only an
// explicit value produces a warning, so a file without the key stays quiet.
func (t HostToggles) Warnings() []string {
	var warnings []string
	if t.Enabled != nil && !*t.Enabled {
		warnings = append(warnings, "Host is switched off in the file")
	}
	if t.BlockExploits != nil && !*t.BlockExploits {
		warnings = append(warnings, "Request filter is off in the file")
	}
	if t.WAFDisabled != nil && *t.WAFDisabled {
		warnings = append(warnings, "WAF is off in the file")
	}
	if t.Application != "" && !models.IsKnownApplication(t.Application) {
		warnings = append(warnings, "Application is not recognised and is not imported")
	}
	return warnings
}
