package services

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
)

// TestMigrateFromLegacyConfig_SaveLeavesCredentialColumnsOutOfTheWrite checks that a managed provider
// update made by the legacy migration writes no credential column, so a stored ciphertext and its key
// version are never rewritten by the managed-provider path.
func TestMigrateFromLegacyConfig_SaveLeavesCredentialColumnsOutOfTheWrite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "managed.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.NotificationConfig{}, &models.Setting{}))
	require.NoError(t, db.Create(&models.Setting{
		Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool", Category: "feature",
	}).Error)
	require.NoError(t, db.Create(&models.NotificationConfig{NotifyWAFBlocks: false, WebhookURL: "https://example.com/webhook"}).Error)
	require.NoError(t, db.Create(&models.NotificationProvider{
		ID: "managed-sealed", Type: "webhook", URL: "https://example.com/webhook", Enabled: true,
		ManagedLegacySecurity: true, NotifySecurityWAFBlocks: true,
		TokenEnc: "sealed-fixture", TokenKeyVersion: 2,
	}).Error)

	var updates []string
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:capture_managed_update", func(tx *gorm.DB) {
		updates = append(updates, tx.Statement.SQL.String())
	}))

	service := NewEnhancedSecurityNotificationService(db)
	require.NoError(t, service.MigrateFromLegacyConfig())

	require.NotEmpty(t, updates, "the flag change must reach the database")
	for _, sql := range updates {
		assert.NotContains(t, sql, "token", "the managed save must not write credential columns")
	}

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", "managed-sealed").Error)
	assert.Equal(t, "sealed-fixture", stored.TokenEnc)
	assert.Equal(t, 2, stored.TokenKeyVersion)
	assert.False(t, stored.NotifySecurityWAFBlocks)
}
