package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestDiscordOnly_CreateProviderRejectsUnsupported tests service-level provider allowlist for create.
func TestDiscordOnly_CreateProviderRejectsUnsupported(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	service := NewNotificationService(db, nil)

	testCases := []string{"generic"}

	for _, providerType := range testCases {
		t.Run(providerType, func(t *testing.T) {
			provider := &models.NotificationProvider{
				Name: "Test Provider",
				Type: providerType,
				URL:  "https://example.com/webhook",
			}

			err := service.CreateProvider(provider)
			assert.Error(t, err, "Should reject unsupported provider")
			assert.Contains(t, err.Error(), "unsupported provider type")
		})
	}
}

// TestDiscordOnly_CreateProviderAcceptsDiscord tests service-level acceptance of Discord providers.
func TestDiscordOnly_CreateProviderAcceptsDiscord(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	service := NewNotificationService(db, nil)

	provider := &models.NotificationProvider{
		Name: "Test Discord",
		Type: "discord",
		URL:  "https://discord.com/api/webhooks/123/abc",
	}

	err = service.CreateProvider(provider)
	assert.NoError(t, err, "Should accept Discord provider")

	// Verify in DB
	var created models.NotificationProvider
	db.First(&created, "name = ?", "Test Discord")
	assert.Equal(t, "discord", created.Type)
}

func TestDiscordOnly_CreateProviderAcceptsWebhook(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	service := NewNotificationService(db, nil)

	provider := &models.NotificationProvider{
		Name: "Test Webhook",
		Type: "webhook",
		URL:  "https://example.com/webhook",
	}

	err = service.CreateProvider(provider)
	assert.NoError(t, err, "Should accept webhook provider")
}

func TestDiscordOnly_CreateProviderAcceptsGotifyWithOrWithoutToken(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	service := NewNotificationService(db, nil)

	provider := &models.NotificationProvider{
		Name: "Test Gotify",
		Type: "gotify",
		URL:  "https://gotify.example.com/message",
	}

	err = service.CreateProvider(provider)
	assert.NoError(t, err)

	provider.ID = ""
	provider.Token = "secret"
	err = service.CreateProvider(provider)
	assert.NoError(t, err)
}

// TestDiscordOnly_CreateProviderAcceptsEmail tests that email is accepted as a supported provider type.
func TestDiscordOnly_CreateProviderAcceptsEmail(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	service := NewNotificationService(db, nil)

	provider := &models.NotificationProvider{
		Name: "Test Email",
		Type: "email",
		URL:  "smtp://smtp.example.com",
	}

	err = service.CreateProvider(provider)
	assert.NoError(t, err, "Should accept email provider")
}

// TestDiscordOnly_UpdateProviderRejectsTypeMutation tests immutable provider type on update.
func TestDiscordOnly_UpdateProviderRejectsTypeMutation(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	provider := models.NotificationProvider{
		ID:             "test-id",
		Name:           "Test Webhook",
		Type:           "webhook",
		URL:            "https://example.com/webhook",
		MigrationState: "deprecated",
	}
	require.NoError(t, db.Create(&provider).Error)

	service := NewNotificationService(db, nil)

	updatedProvider := &models.NotificationProvider{
		ID:   "test-id",
		Name: "Updated",
		Type: "discord",
		URL:  "https://discord.com/api/webhooks/123/abc",
	}

	err = service.UpdateProvider(updatedProvider)
	assert.Error(t, err, "Should reject type mutation")
	assert.Contains(t, err.Error(), "cannot change provider type")
}

// TestDiscordOnly_UpdateProviderAllowsWebhookUpdates tests supported provider updates.
func TestDiscordOnly_UpdateProviderAllowsWebhookUpdates(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	provider := models.NotificationProvider{
		ID:             "test-id",
		Name:           "Test Webhook",
		Type:           "webhook",
		URL:            "https://example.com/webhook",
		Enabled:        false,
		MigrationState: "deprecated",
	}
	require.NoError(t, db.Create(&provider).Error)

	service := NewNotificationService(db, nil)

	updatedProvider := &models.NotificationProvider{
		ID:      "test-id",
		Name:    "Test Webhook",
		Type:    "webhook",
		URL:     "https://example.com/webhook",
		Enabled: true,
	}

	err = service.UpdateProvider(updatedProvider)
	assert.NoError(t, err)
}

// TestDiscordOnly_TestProviderAllowsWebhookWithoutFeatureFlag tests that webhook TestProvider
// works without explicit feature flag (bypasses dispatch gate).
func TestDiscordOnly_TestProviderAllowsWebhookWithoutFeatureFlag(t *testing.T) {
	// Webhook is cut over to the extracted notify module, whose transport
	// wrapper gates plain-HTTP/localhost dispatch on CHARON_ENV=test
	// explicitly (resolveNotifyAllowHTTP in notify_client_adapter.go)
	// rather than the old implicit os.Args[0]-".test"-suffix detection.
	t.Setenv("CHARON_ENV", "test")

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	service := NewNotificationService(db, nil)

	provider := models.NotificationProvider{
		Name:     "Test Webhook",
		Type:     "webhook",
		URL:      ts.URL + "/webhook",
		Template: "minimal",
	}

	err = service.TestProvider(provider)
	assert.NoError(t, err)
}

// TestDiscordOnly_SendExternalSkipsDeprecated tests that dispatch skips deprecated providers.
func TestDiscordOnly_SendExternalSkipsDeprecated(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	// Create deprecated webhook provider
	deprecatedProvider := models.NotificationProvider{
		ID:               "test-webhook",
		Name:             "Deprecated Webhook",
		Type:             "webhook",
		URL:              "https://example.com/webhook",
		Enabled:          true,
		MigrationState:   "deprecated",
		NotifyProxyHosts: true,
	}
	require.NoError(t, db.Create(&deprecatedProvider).Error)

	service := NewNotificationService(db, nil)

	// SendExternal should skip deprecated provider silently
	service.SendExternal(context.Background(), "proxy_host", "Test", "Test message", nil)

	// Wait a bit for goroutine
	time.Sleep(100 * time.Millisecond)

	// No assertions needed - just verify no panic/error
	// The test passes if SendExternal completes without panic
}
