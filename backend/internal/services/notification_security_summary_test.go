package services

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// dispatchObserved reports whether SendExternal delivers eventType to the provider rows stored in db.
// Sends run in the background, so the capturing transport is polled for a short window.
func dispatchObserved(t *testing.T, db *gorm.DB, eventType string) bool {
	t.Helper()
	wrapper, rt := newCapturingWrapper()
	svc := NewNotificationService(db, nil, WithNotifyTransportWrapper(wrapper))
	svc.SendExternal(context.Background(), eventType, "Title", "Message", nil)

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, body := rt.last(); body != nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestSecurityEventSubscriptions_HasMatchesSendExternalDispatch(t *testing.T) {
	type flag struct {
		key   string
		value string
	}
	cases := []struct {
		name         string
		providerType string
		enabled      bool
		box          func(p *models.NotificationProvider)
		flags        []flag
		kind         string
	}{
		{
			name:         "discord with the WAF box ticked",
			providerType: "discord",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityWAFBlocks = true },
			kind:         NotificationEventSecurityWAF,
		},
		{
			name:         "discord with the CrowdSec box ticked, asking about WAF",
			providerType: "discord",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityCrowdSecDecisions = true },
			kind:         NotificationEventSecurityWAF,
		},
		{
			name:         "discord with the CrowdSec box ticked, asking about CrowdSec",
			providerType: "discord",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityCrowdSecDecisions = true },
			kind:         NotificationEventSecurityCrowdSec,
		},
		{
			name:         "disabled provider with the box ticked",
			providerType: "discord",
			enabled:      false,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityACLDenies = true },
			kind:         NotificationEventSecurityACL,
		},
		{
			name:         "gotify with the box ticked and its type switched off",
			providerType: "gotify",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityRateLimitHits = true },
			flags:        []flag{{FlagGotifyServiceEnabled, "false"}},
			kind:         NotificationEventSecurityRateLimit,
		},
		{
			name:         "gotify with the box ticked and its type on by default",
			providerType: "gotify",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityRateLimitHits = true },
			kind:         NotificationEventSecurityRateLimit,
		},
		{
			name:         "webhook with the ACL box ticked",
			providerType: "webhook",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityACLDenies = true },
			kind:         NotificationEventSecurityACL,
		},
		{
			name:         "email with the box ticked and email sending off by default",
			providerType: "email",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityWAFBlocks = true },
			kind:         NotificationEventSecurityWAF,
		},
		{
			name:         "unsupported type with the box ticked",
			providerType: "smtp-legacy",
			enabled:      true,
			box:          func(p *models.NotificationProvider) { p.NotifySecurityWAFBlocks = true },
			kind:         NotificationEventSecurityWAF,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupNotificationTestDB(t)
			require.NoError(t, db.AutoMigrate(&models.Setting{}))
			for _, f := range tc.flags {
				require.NoError(t, db.Create(&models.Setting{Key: f.key, Value: f.value, Category: "feature"}).Error)
			}
			provider := models.NotificationProvider{
				Name:     "security-provider",
				Type:     tc.providerType,
				URL:      providerTestURL(tc.providerType),
				Enabled:  tc.enabled,
				Template: "minimal",
			}
			tc.box(&provider)
			require.NoError(t, db.Create(&provider).Error)

			svc := NewNotificationService(db, nil)
			subs, err := svc.SecurityEventSubscriptions()
			require.NoError(t, err)

			assert.Equal(t, dispatchObserved(t, db, tc.kind), subs.Has(tc.kind),
				"Has(%s) must match what SendExternal dispatches", tc.kind)
		})
	}
}

func TestSecurityEventSubscriptions_HasReportsEachKindIndependently(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "crowdsec-only", Type: "discord", URL: "https://discord.com/api/webhooks/1/t",
		Enabled: true, Template: "minimal", NotifySecurityCrowdSecDecisions: true,
	}).Error)

	subs, err := NewNotificationService(db, nil).SecurityEventSubscriptions()
	require.NoError(t, err)
	assert.Equal(t, SecurityEventSubscriptions{CrowdSec: true}, subs)
	assert.True(t, subs.Has(NotificationEventSecurityCrowdSec))
	assert.False(t, subs.Has(NotificationEventSecurityWAF))
	assert.False(t, subs.Has(NotificationEventSecurityACL))
	assert.False(t, subs.Has(NotificationEventSecurityRateLimit))
	assert.False(t, subs.Has("uptime"), "a kind that is not a security kind is never subscribed here")
}

func TestSecurityEventSubscriptions_QueryErrorIsReturned(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.NotificationProvider{}))

	_, err := NewNotificationService(db, nil).SecurityEventSubscriptions()
	assert.Error(t, err)
}

// providerTestURL returns a provider URL that its type accepts. Dispatch goes through a capturing transport, so the
// URL only has to pass the type's own validation.
func providerTestURL(providerType string) string {
	if providerType == "discord" {
		return "https://discord.com/api/webhooks/1/token"
	}
	return "https://example.com/hook/token"
}

func TestSecurityNotificationSummary_EnabledWhenAnyKindIsSent(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "gotify-crowdsec", Type: "gotify", URL: providerTestURL("gotify"),
		Enabled: true, Template: "minimal", NotifySecurityCrowdSecDecisions: true,
	}).Error)

	summary, err := NewNotificationService(db, nil).SecurityNotificationSummary()
	require.NoError(t, err)
	assert.Equal(t, &SecurityNotificationSummary{
		Enabled:                 true,
		SecurityCrowdSecEnabled: true,
	}, summary)
}

func TestSecurityNotificationSummary_CountsSupportedSwitchedOnTypesOnly(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}))
	require.NoError(t, db.Create(&models.Setting{
		Key: FlagGotifyServiceEnabled, Value: "false", Type: "bool", Category: "feature",
	}).Error)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "ntfy-waf", Type: "ntfy", URL: providerTestURL("ntfy"),
		Enabled: true, Template: "minimal", NotifySecurityWAFBlocks: true,
	}).Error)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "webpush-acl", Type: "webpush", URL: providerTestURL("webpush"),
		Enabled: true, Template: "minimal", NotifySecurityACLDenies: true,
	}).Error)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "gotify-ratelimit-off", Type: "gotify", URL: providerTestURL("gotify"),
		Enabled: true, Template: "minimal", NotifySecurityRateLimitHits: true,
	}).Error)

	summary, err := NewNotificationService(db, nil).SecurityNotificationSummary()
	require.NoError(t, err)
	assert.Equal(t, &SecurityNotificationSummary{
		Enabled:            true,
		SecurityWAFEnabled: true,
		SecurityACLEnabled: true,
	}, summary)
}

func TestSecurityNotificationSummary_DisabledWhenNoBoxIsTicked(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "disabled-waf", Type: "discord", URL: providerTestURL("discord"),
		Enabled: false, Template: "minimal", NotifySecurityWAFBlocks: true,
	}).Error)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "no-boxes", Type: "discord", URL: providerTestURL("discord"),
		Enabled: true, Template: "minimal",
	}).Error)

	summary, err := NewNotificationService(db, nil).SecurityNotificationSummary()
	require.NoError(t, err)
	assert.Equal(t, &SecurityNotificationSummary{}, summary)
}

func TestSecurityNotificationSummary_QueryErrorIsReturned(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.NotificationProvider{}))

	summary, err := NewNotificationService(db, nil).SecurityNotificationSummary()
	assert.Error(t, err)
	assert.Nil(t, summary)
}
