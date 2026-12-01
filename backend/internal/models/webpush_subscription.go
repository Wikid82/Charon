package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// WebPushSubscription is one browser/device's Web Push destination,
// created when an authenticated Charon user's browser completes
// PushManager.subscribe() and POSTs the resulting PushSubscription to the
// backend. Each row is fanned out to individually by
// NotificationService.dispatchWebPushViaNotify (one webpush.Client per
// row), all sharing the parent NotificationProvider's VAPID identity.
type WebPushSubscription struct {
	ID         string `gorm:"primaryKey" json:"id"`
	ProviderID string `gorm:"index;not null" json:"provider_id"` // FK -> NotificationProvider.ID (Type="webpush")
	UserID     string `gorm:"index;not null" json:"user_id"`     // FK -> User.ID; owner, for scoped unsubscribe

	// PushSubscription destination (from the browser's PushSubscription
	// object; see webpush.Config's matching field doc comments).
	Endpoint   string `gorm:"uniqueIndex;type:text;not null" json:"endpoint"`
	P256dh     string `gorm:"type:text;not null" json:"-"`             // subscriber DH public key; not attacker-sensitive but never needed client-side after registration
	Auth       string `gorm:"-" json:"-"`                              // in-memory subscriber auth secret; stored as LegacyAuth or AuthEnc
	LegacyAuth string `gorm:"column:auth;type:text;not null" json:"-"` // Subscriber auth secret as entered when no encryption key is configured

	// Display/diagnostic metadata, not used for dispatch.
	UserAgent string `json:"user_agent,omitempty" gorm:"type:text"`

	// Pruning bookkeeping (dispatch fan-out — notify_webpush_adapter.go).
	LastSeenAt    time.Time  `json:"last_seen_at"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
	FailureCount  int        `json:"failure_count" gorm:"default:0"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Encrypted subscriber auth secret, same scheme as NotificationProvider.TokenEnc. Declared last so
	// an upgraded table has the same column order as a fresh one.
	AuthEnc                string `gorm:"column:auth_enc;type:text" json:"-"`
	SubscriptionKeyVersion int    `gorm:"column:auth_key_version;not null;default:0" json:"-"`
}

func (s *WebPushSubscription) BeforeCreate(tx *gorm.DB) (err error) {
	if s.ID == "" {
		s.ID = uuid.New().String()
	}
	return
}

// HasStoredAuth reports whether the subscriber auth secret is stored, in either form.
func (s *WebPushSubscription) HasStoredAuth() bool {
	return s.AuthEnc != "" || s.LegacyAuth != ""
}

// BeforeSave rejects a row whose in-memory auth secret was not sealed into a stored column.
func (s *WebPushSubscription) BeforeSave(_ *gorm.DB) error {
	if s.Auth != "" && s.AuthEnc == "" && s.LegacyAuth == "" {
		return ErrSecretNotSealed
	}
	return nil
}
