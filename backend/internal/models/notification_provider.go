package models

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type NotificationProvider struct {
	ID             string     `gorm:"primaryKey" json:"id"`
	Name           string     `json:"name" gorm:"index"`
	Type           string     `json:"type" gorm:"index"`                         // provider type; see services.IsSupportedNotificationProviderType
	URL            string     `json:"url"`                                       // destination URL (or recipients for email, chat id for Telegram, user key for Pushover)
	Token          string     `gorm:"-" json:"-"`                                // In-memory credential (e.g., Gotify token); stored as LegacyToken or TokenEnc
	LegacyToken    string     `gorm:"column:token" json:"-"`                     // Stored credential as entered when no encryption key is configured (empty on encrypted rows)
	HasToken       bool       `json:"has_token" gorm:"-"`                        // Computed: indicates whether a token is set (never exposes raw value)
	Engine         string     `json:"engine,omitempty" gorm:"index"`             // notify_v1 (notify-only runtime)
	Config         string     `json:"config"`                                    // JSON payload template for custom webhooks
	ServiceConfig  string     `json:"service_config,omitempty" gorm:"type:text"` // JSON blob for typed service config
	LegacyURL      string     `json:"legacy_url,omitempty"`                      // Audit field: preserved original URL during migration
	Template       string     `json:"template" gorm:"default:minimal"`           // minimal|detailed|custom
	MigrationState string     `json:"migration_state,omitempty" gorm:"index"`    // pending | migrated | deprecated
	MigrationError string     `json:"migration_error,omitempty" gorm:"type:text"`
	LastMigratedAt *time.Time `json:"last_migrated_at,omitempty"`
	Enabled        bool       `json:"enabled" gorm:"index"`

	// Pinglet is the typed view of ServiceConfig for a "pinglet" provider. It is computed by the
	// handler from the stored JSON and, on requests, carries the settings the client sent. Never stored.
	Pinglet *PingletSettings `json:"pinglet,omitempty" gorm:"-"`

	// Notification Preferences
	NotifyProxyHosts    bool `json:"notify_proxy_hosts" gorm:"default:true"`
	NotifyRemoteServers bool `json:"notify_remote_servers" gorm:"default:true"`
	NotifyDomains       bool `json:"notify_domains" gorm:"default:true"`
	NotifyCerts         bool `json:"notify_certs" gorm:"default:true"`
	NotifyUptime        bool `json:"notify_uptime" gorm:"default:true"`

	// Security Event Notifications (Provider-based)
	NotifySecurityWAFBlocks         bool `json:"notify_security_waf_blocks" gorm:"default:false"`
	NotifySecurityACLDenies         bool `json:"notify_security_acl_denies" gorm:"default:false"`
	NotifySecurityRateLimitHits     bool `json:"notify_security_rate_limit_hits" gorm:"default:false"`
	NotifySecurityCrowdSecDecisions bool `json:"notify_security_crowdsec_decisions" gorm:"column:notify_security_crowdsec_decisions;default:false"`

	// Managed Legacy Provider Marker
	ManagedLegacySecurity bool `json:"managed_legacy_security" gorm:"index;default:false"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Encrypted credential: TokenEnc holds the ciphertext and TokenKeyVersion its key version.
	// Writers keep exactly one of TokenEnc and LegacyToken non-empty. The columns are declared
	// last so an upgraded table has the same column order as a fresh one.
	TokenEnc        string `gorm:"column:token_enc;type:text" json:"-"`
	TokenKeyVersion int    `gorm:"column:token_key_version;not null;default:0" json:"-"`
}

// PingletSettings is the client-facing shape of a Pinglet provider's settings. It is not persisted
// as columns: the server stores it as JSON in ServiceConfig. BaseURL empty means https://pinglet.dev.
type PingletSettings struct {
	Namespace string `json:"namespace"`
	Topic     string `json:"topic"`
	BaseURL   string `json:"base_url"`
	Priority  string `json:"priority"`
	Level     string `json:"level"`
}

func (n *NotificationProvider) BeforeCreate(tx *gorm.DB) (err error) {
	if n.ID == "" {
		n.ID = uuid.New().String()
	}
	// Set defaults if not explicitly set (though gorm default tag handles DB side)
	// We can't easily distinguish between false and unset for bools here without pointers,
	// but for new creations via API, we can assume the frontend sends what it wants.
	// If we wanted to force defaults in Go:
	// n.NotifyProxyHosts = true ...
	if strings.TrimSpace(n.Template) == "" {
		if strings.TrimSpace(n.Config) != "" {
			n.Template = "custom"
		} else {
			n.Template = "minimal"
		}
	}
	return
}

// ErrSecretNotSealed is returned when a row is saved with an in-memory credential
// that no writer sealed into a stored column. Failing closed keeps the value from
// being dropped silently.
var ErrSecretNotSealed = errors.New("stored credential was not sealed before saving")

// HasStoredToken reports whether a credential is stored, in either form.
func (n *NotificationProvider) HasStoredToken() bool {
	return n.TokenEnc != "" || n.LegacyToken != ""
}

// BeforeSave rejects a row whose in-memory credential was not sealed into a stored column.
func (n *NotificationProvider) BeforeSave(_ *gorm.DB) error {
	if n.Token != "" && n.TokenEnc == "" && n.LegacyToken == "" {
		return ErrSecretNotSealed
	}
	return nil
}
