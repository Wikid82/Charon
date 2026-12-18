package services

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	notify "github.com/styxworks/hermes"
)

// TestNotificationProviderTypes_PinsCurrentPolicy pins the answers every lookup gave before the
// metadata table existed, for each of the nine current provider types.
func TestNotificationProviderTypes_PinsCurrentPolicy(t *testing.T) {
	tests := []struct {
		providerType string
		jsonTemplate bool
		hasToken     bool
		flagKey      string
		flagDefault  bool
	}{
		{"discord", true, false, "", true},
		{"email", false, false, FlagEmailServiceEnabled, false},
		{"gotify", true, true, FlagGotifyServiceEnabled, true},
		{"webhook", true, false, FlagWebhookServiceEnabled, true},
		{"telegram", true, true, FlagTelegramServiceEnabled, true},
		{"slack", true, true, FlagSlackServiceEnabled, true},
		{"pushover", true, true, FlagPushoverServiceEnabled, true},
		{"ntfy", true, true, FlagNtfyServiceEnabled, true},
		{"webpush", true, true, FlagWebPushServiceEnabled, true},
		{"pinglet", true, true, FlagPingletServiceEnabled, true},
	}

	for _, tt := range tests {
		t.Run(tt.providerType, func(t *testing.T) {
			spec, ok := lookupProviderType(tt.providerType)
			require.True(t, ok)
			assert.Equal(t, tt.jsonTemplate, spec.JSONTemplates)
			assert.Equal(t, tt.hasToken, spec.HasToken)
			assert.Equal(t, tt.flagKey, spec.FlagKey)
			assert.Equal(t, tt.flagDefault, spec.FlagDefault)
		})
	}
}

func TestSupportedNotificationProviderTypes_ListsTenSortedTypes(t *testing.T) {
	want := []string{"discord", "email", "gotify", "ntfy", "pinglet", "pushover", "slack", "telegram", "webhook", "webpush"}
	assert.Equal(t, want, SupportedNotificationProviderTypes())
	assert.True(t, sort.StringsAreSorted(SupportedNotificationProviderTypes()))
}

func TestLookupProviderType_NormalisesCaseAndWhitespace(t *testing.T) {
	for _, raw := range []string{"Gotify", " ntfy ", "WEBHOOK", "\tslack\n"} {
		_, ok := lookupProviderType(raw)
		assert.True(t, ok, "lookupProviderType(%q)", raw)
	}
	_, ok := lookupProviderType("generic")
	assert.False(t, ok, "generic is a legacy alias, not an allowlisted type")
	_, ok = lookupProviderType("")
	assert.False(t, ok)
}

func TestSupportsJSONTemplates_GenericLegacyAlias(t *testing.T) {
	assert.True(t, supportsJSONTemplates("generic"))
	assert.True(t, supportsJSONTemplates(" Discord "))
	assert.False(t, supportsJSONTemplates("email"))
	assert.False(t, supportsJSONTemplates("unknown"))
}

func TestIsSupportedNotificationProviderType_Lookup(t *testing.T) {
	for _, providerType := range SupportedNotificationProviderTypes() {
		assert.True(t, isSupportedNotificationProviderType(providerType), providerType)
		assert.True(t, IsSupportedNotificationProviderType(providerType), providerType)
	}
	assert.True(t, isSupportedNotificationProviderType("Email"))
	assert.False(t, isSupportedNotificationProviderType("generic"))
	assert.False(t, IsSupportedNotificationProviderType("legacy_sms"))
}

// TestProviderTypeHasToken_NormalisesInput documents the intentional broadening: the lookup now
// lower-cases and trims, where the former bare switch was case-sensitive.
func TestProviderTypeHasToken_NormalisesInput(t *testing.T) {
	assert.True(t, ProviderTypeHasToken("Gotify"))
	assert.True(t, ProviderTypeHasToken(" ntfy "))
	assert.True(t, ProviderTypeHasToken("webpush"), "Web Push keeps its server-generated VAPID key as a credential")
	assert.False(t, ProviderTypeHasToken("webhook"))
	assert.False(t, ProviderTypeHasToken("discord"))
	assert.False(t, ProviderTypeHasToken("unknown"))
}

func TestIsDispatchEnabled_FromTable(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}))
	svc := NewNotificationService(db, nil)

	// Discord has no flag and is always dispatchable.
	assert.True(t, svc.isDispatchEnabled("discord"))
	// Email is off by default; the other flagged types are on by default.
	assert.False(t, svc.isDispatchEnabled("email"))
	assert.True(t, svc.isDispatchEnabled("gotify"))
	assert.True(t, svc.isDispatchEnabled(" WebPush "))
	// Unknown types are never dispatchable.
	assert.False(t, svc.isDispatchEnabled("generic"))
	assert.False(t, svc.isDispatchEnabled("unknown"))

	require.NoError(t, db.Create(&models.Setting{Key: FlagNtfyServiceEnabled, Value: "false"}).Error)
	assert.False(t, svc.isDispatchEnabled("ntfy"))
}

// TestSupportedNotificationProviderTypes_AreRegistered is the derived drift guard: every type the
// table allowlists must have its package blank-imported and registered with the Hermes registry.
func TestSupportedNotificationProviderTypes_AreRegistered(t *testing.T) {
	registered := make(map[string]struct{}, len(notify.RegisteredTypes()))
	for _, name := range notify.RegisteredTypes() {
		registered[name] = struct{}{}
	}

	for _, providerType := range SupportedNotificationProviderTypes() {
		_, ok := registered[providerType]
		assert.True(t, ok, "provider type %q is in the metadata table but not registered in the notify registry", providerType)
	}
}
