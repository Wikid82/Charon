package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// TestFinalBlocker2_TokenNotExposed tests that provider tokens are not exposed in API responses.
func TestFinalBlocker2_TokenNotExposed(t *testing.T) {
	db := setupSecurityNotificationTestDB(t)

	// Create a gotify provider with token
	provider := &models.NotificationProvider{
		Name:                    "Gotify Provider",
		Type:                    "gotify",
		URL:                     "https://gotify.example.com",
		LegacyToken:             "secret_gotify_token_12345",
		Enabled:                 true,
		NotifySecurityWAFBlocks: true,
	}
	require.NoError(t, db.Create(provider).Error)

	// Fetch provider via API simulation
	var fetchedProvider models.NotificationProvider
	err := db.First(&fetchedProvider, "id = ?", provider.ID).Error
	require.NoError(t, err)

	// Serialize to JSON (simulating API response)
	jsonBytes, err := json.Marshal(fetchedProvider)
	require.NoError(t, err)

	// Parse back to map to check field presence
	var response map[string]interface{}
	err = json.Unmarshal(jsonBytes, &response)
	require.NoError(t, err)

	// Token field should NOT be present in JSON
	_, tokenExists := response["token"]
	assert.False(t, tokenExists, "Token field should not be present in JSON response (json:\"-\" tag)")

	// But Token should still be accessible in Go code
	assert.Equal(t, "secret_gotify_token_12345", fetchedProvider.LegacyToken, "Token should still be accessible in Go code")
}

// TestFinalBlocker3_SupportedProviderTypes_WebhookDiscordSlackGotifyOnly tests that only supported types are processed.
func TestFinalBlocker3_SupportedProviderTypes_WebhookDiscordSlackGotifyOnly(t *testing.T) {
	db := setupSecurityNotificationTestDB(t)

	// Create providers of various types
	supportedTypes := []string{"webhook", "discord", "slack", "gotify"}
	unsupportedTypes := []string{"telegram", "generic", "unknown"}

	// Create supported providers
	for _, providerType := range supportedTypes {
		provider := &models.NotificationProvider{
			Name:                    providerType + " provider",
			Type:                    providerType,
			Enabled:                 true,
			NotifySecurityWAFBlocks: true,
		}
		require.NoError(t, db.Create(provider).Error)
	}

	// Create unsupported providers
	for _, providerType := range unsupportedTypes {
		provider := &models.NotificationProvider{
			Name:                    providerType + " provider",
			Type:                    providerType,
			Enabled:                 true,
			NotifySecurityWAFBlocks: true,
		}
		require.NoError(t, db.Create(provider).Error)
	}

	service := services.NewNotificationService(db, nil)
	handler := NewSecurityNotificationHandler(service)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/v1/notifications/settings/security", http.NoBody)

	handler.GetSettings(c)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.NotificationConfig
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	// WAF should be enabled because supported types have it enabled
	// Unsupported types should be filtered out and not affect the aggregation
	assert.True(t, response.NotifyWAFBlocks, "WAF should be enabled (supported providers have it enabled)")
}

// TestFinalBlocker3_SupportedProviderTypes_UnsupportedTypesIgnored tests that unsupported types are completely filtered out.
func TestFinalBlocker3_SupportedProviderTypes_UnsupportedTypesIgnored(t *testing.T) {
	db := setupSecurityNotificationTestDB(t)

	// Create ONLY unsupported providers
	unsupportedTypes := []string{"sms", "generic"}

	for _, providerType := range unsupportedTypes {
		provider := &models.NotificationProvider{
			Name:                    providerType + " provider",
			Type:                    providerType,
			Enabled:                 true,
			NotifySecurityWAFBlocks: true,
			NotifySecurityACLDenies: true,
		}
		require.NoError(t, db.Create(provider).Error)
	}

	service := services.NewNotificationService(db, nil)
	handler := NewSecurityNotificationHandler(service)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/v1/notifications/settings/security", http.NoBody)

	handler.GetSettings(c)

	assert.Equal(t, http.StatusOK, w.Code)

	var response models.NotificationConfig
	err := json.Unmarshal(w.Body.Bytes(), &response)
	require.NoError(t, err)

	// All providers are unsupported, so all flags should be false
	assert.False(t, response.NotifyWAFBlocks, "WAF should be disabled (no supported providers)")
	assert.False(t, response.NotifyACLDenies, "ACL should be disabled (no supported providers)")
	assert.False(t, response.NotifyRateLimitHits, "Rate limit should be disabled (no supported providers)")
}

// TestBlocker2_GETReturnsSecurityFields tests GET returns security_* fields per spec.
// Blocker 2: Compatibility endpoint contract must use explicit security_* payload fields per spec.
func TestBlocker2_GETReturnsSecurityFields(t *testing.T) {
	db := setupSecurityNotificationTestDB(t)

	provider := &models.NotificationProvider{
		Name:                        "Test Provider",
		Type:                        "webhook",
		Enabled:                     true,
		NotifySecurityWAFBlocks:     true,
		NotifySecurityACLDenies:     false,
		NotifySecurityRateLimitHits: true,
	}
	require.NoError(t, db.Create(provider).Error)

	service := services.NewNotificationService(db, nil)
	handler := NewSecurityNotificationHandler(service)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/api/v1/notifications/settings/security", http.NoBody)

	handler.GetSettings(c)

	assert.Equal(t, http.StatusOK, w.Code)

	// Blocker 2 Fix: Verify API returns security_* field names per spec
	var rawResponse map[string]interface{}
	err := json.Unmarshal(w.Body.Bytes(), &rawResponse)
	require.NoError(t, err)

	// Check field names in JSON (not Go struct field names)
	assert.Equal(t, true, rawResponse["security_waf_enabled"], "API should return security_waf_enabled=true")
	assert.Equal(t, false, rawResponse["security_acl_enabled"], "API should return security_acl_enabled=false")
	assert.Equal(t, true, rawResponse["security_rate_limit_enabled"], "API should return security_rate_limit_enabled=true")

	// Verify notify_* fields are NOT present (spec drift check)
	_, hasNotifyWAF := rawResponse["notify_waf_blocks"]
	assert.False(t, hasNotifyWAF, "API should NOT expose notify_waf_blocks (use security_waf_enabled)")
}
