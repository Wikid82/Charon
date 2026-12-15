package models

import (
	"fmt"
	"strings"
	"time"
)

// ProxyHost represents a reverse proxy configuration.
type ProxyHost struct {
	ID          uint   `json:"-" gorm:"primaryKey"`
	UUID        string `json:"uuid" gorm:"uniqueIndex;not null"`
	Name        string `json:"name" gorm:"index"`
	DomainNames string `json:"domain_names" gorm:"not null;index"` // Comma-separated list
	// PathPrefix limits the host to requests whose path is PathPrefix or lies under it ("/deploy" matches "/deploy" and
	// "/deploy/..."). Empty means every path. Stored as normalized by the service.
	PathPrefix     string `json:"path_prefix" gorm:"not null;default:''"`
	ForwardScheme  string `json:"forward_scheme" gorm:"default:http"`
	ForwardHost    string `json:"forward_host" gorm:"not null;index"`
	ForwardPort    int    `json:"forward_port" gorm:"not null"`
	SSLForced      bool   `json:"ssl_forced" gorm:"default:false"`
	HTTP2Support   bool   `json:"http2_support" gorm:"default:true"`
	HSTSEnabled    bool   `json:"hsts_enabled" gorm:"default:false"`
	HSTSSubdomains bool   `json:"hsts_subdomains" gorm:"default:false"`
	BlockExploits  bool   `json:"block_exploits" gorm:"default:true"`
	// BlockExploitsMonitor, when on together with BlockExploits, records matching requests instead of refusing them.
	BlockExploitsMonitor bool            `json:"block_exploits_monitor" gorm:"default:false"`
	WebsocketSupport     bool            `json:"websocket_support" gorm:"default:false"`
	Application          string          `json:"application" gorm:"default:none"` // none, plex, jellyfin, emby, homeassistant, nextcloud, vaultwarden
	Enabled              bool            `json:"enabled" gorm:"default:true;index"`
	CertificateID        *uint           `json:"certificate_id" gorm:"index"`
	Certificate          *SSLCertificate `json:"certificate" gorm:"foreignKey:CertificateID"`
	AccessListID         *uint           `json:"access_list_id" gorm:"index"`
	AccessList           *AccessList     `json:"access_list" gorm:"foreignKey:AccessListID"`
	Locations            []Location      `json:"locations" gorm:"foreignKey:ProxyHostID;constraint:OnDelete:CASCADE"`
	AdvancedConfig       string          `json:"advanced_config" gorm:"type:text"`
	AdvancedConfigBackup string          `json:"advanced_config_backup" gorm:"type:text"`

	// Forward Auth / User Gateway settings
	// When enabled, Caddy will use forward_auth to verify user access via Charon
	ForwardAuthEnabled bool `json:"forward_auth_enabled" gorm:"default:false"`

	// Basic auth gate: one username and password that Caddy checks before the upstream. Independent of forward auth.
	// The password is stored only as a bcrypt hash and is never serialized. BasicAuthPasswordSet is computed from the
	// hash (AfterFind and RefreshBasicAuthState), never persisted, and never trusted from client input.
	BasicAuthEnabled      bool   `json:"basic_auth_enabled" gorm:"default:false"`
	BasicAuthUsername     string `json:"basic_auth_username" gorm:"not null;default:''"`
	BasicAuthPasswordHash string `json:"-" gorm:"not null;default:''"`
	BasicAuthPasswordSet  bool   `json:"basic_auth_password_set" gorm:"-"`

	// WAF override - when true, disables WAF for this specific host
	WAFDisabled bool `json:"waf_disabled" gorm:"default:false"`

	// Security Headers Configuration
	// Either reference a profile OR use inline settings
	SecurityHeaderProfileID *uint                  `json:"security_header_profile_id" gorm:"index"`
	SecurityHeaderProfile   *SecurityHeaderProfile `json:"security_header_profile" gorm:"foreignKey:SecurityHeaderProfileID"`

	// Inline security header settings (used when no profile is selected)
	// These override profile settings if both are set
	SecurityHeadersEnabled bool   `json:"security_headers_enabled" gorm:"default:true"`
	SecurityHeadersCustom  string `json:"security_headers_custom" gorm:"type:text"` // JSON for custom headers

	// EnableStandardHeaders controls whether standard proxy headers are added
	// Default: true for NEW hosts, false for EXISTING hosts (via migration/seed update)
	// When true: Adds X-Real-IP, X-Forwarded-Proto, X-Forwarded-Host, X-Forwarded-Port
	// When false: Old behavior (headers only with WebSocket or application-specific)
	// X-Forwarded-For is handled natively by Caddy (not explicitly set)
	EnableStandardHeaders *bool `json:"enable_standard_headers,omitempty" gorm:"default:true"`

	// DNS Challenge configuration
	DNSProviderID   *uint        `json:"dns_provider_id,omitempty" gorm:"index"`
	DNSProvider     *DNSProvider `json:"dns_provider,omitempty" gorm:"foreignKey:DNSProviderID"`
	UseDNSChallenge bool         `json:"use_dns_challenge" gorm:"default:false"`

	// Proxy Group assignment
	ProxyGroupID *uint       `json:"-" gorm:"index"`
	ProxyGroup   *ProxyGroup `json:"proxy_group,omitempty" gorm:"foreignKey:ProxyGroupID"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// domainList splits DomainNames into trimmed entries. Entries may be blank.
func (h *ProxyHost) domainList() []string {
	parts := strings.Split(h.DomainNames, ",")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
	}
	return parts
}

// FirstDomain returns the first trimmed domain ("" when none).
func (h *ProxyHost) FirstDomain() string {
	return h.domainList()[0]
}

// LaunchDomain returns the first domain that is not a wildcard, or "" when every domain is a wildcard or blank.
func (h *ProxyHost) LaunchDomain() string {
	for _, domain := range h.domainList() {
		if domain != "" && !strings.HasPrefix(domain, "*") {
			return domain
		}
	}
	return ""
}

// HasPathPrefix reports whether the host is limited to a path prefix rather than every path.
func (h *ProxyHost) HasPathPrefix() bool {
	return h.PathPrefix != ""
}

// PublicURL returns scheme://domain+PathPrefix for the given domain: https when SSLForced, else http.
func (h *ProxyHost) PublicURL(domain string) string {
	scheme := "http"
	if h.SSLForced {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s%s", scheme, domain, h.PathPrefix)
}

// DisplayName returns Name, or domain+PathPrefix when Name is empty, so two hosts on one domain stay distinct.
// Callers pass the fallback domain they want: uptime uses FirstDomain and the launcher uses LaunchDomain.
func (h *ProxyHost) DisplayName(domain string) string {
	if h.Name == "" {
		return domain + h.PathPrefix
	}
	return h.Name
}

// IsKnownApplication reports whether app is one of the application presets a ProxyHost can use ("none" included).
func IsKnownApplication(app string) bool {
	switch app {
	case "none", "plex", "jellyfin", "emby", "homeassistant", "nextcloud", "vaultwarden":
		return true
	}
	return false
}
