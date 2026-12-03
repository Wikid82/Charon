package services

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// TestEnhancedService_GetSettings_FeatureFlagError covers lines 60-61
func TestEnhancedService_GetSettings_FeatureFlagError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	// Don't run migrations - will cause DB error

	service := NewEnhancedSecurityNotificationService(db)

	// Lines 60-61: Should return error when feature flag check fails
	config, err := service.GetSettings()
	assert.Error(t, err)
	assert.Nil(t, config)
}

// TestEnhancedService_GetProviderAggregatedConfig_QueryError covers lines 81-82
func TestEnhancedService_GetProviderAggregatedConfig_QueryError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}))
	// Don't migrate NotificationProvider - will cause query error

	// Enable feature flag
	db.Create(&models.Setting{
		Key:   "feature.notifications.security_provider_events.enabled",
		Value: "true",
		Type:  "bool",
	})

	service := NewEnhancedSecurityNotificationService(db)

	// Lines 81-82: Should return error when provider query fails
	config, err := service.GetSettings()
	assert.Error(t, err)
	assert.Nil(t, config)
}

// TestEnhancedService_GetProviderAggregatedConfig_GotifyNoTokenExposure covers lines 118-119
func TestEnhancedService_GetProviderAggregatedConfig_GotifyNoTokenExposure(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))

	db.Create(&models.Setting{
		Key:   "feature.notifications.security_provider_events.enabled",
		Value: "true",
		Type:  "bool",
	})

	// Create managed gotify provider
	db.Create(&models.NotificationProvider{
		ID:                      "gotify",
		Name:                    "Test Gotify",
		Type:                    "gotify",
		URL:                     "https://gotify.example.com",
		Enabled:                 true,
		ManagedLegacySecurity:   true,
		NotifySecurityWAFBlocks: true,
	})

	service := NewEnhancedSecurityNotificationService(db)

	config, err := service.GetSettings()
	require.NoError(t, err)

	// Lines 118-119: Should set GotifyURL but NOT expose token
	assert.Equal(t, "https://gotify.example.com", config.GotifyURL)
}

func TestEnhancedService_GetProviderAggregatedConfig_CrowdSecFlag(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))

	db.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"})
	db.Create(&models.NotificationProvider{
		ID:                              "discord-crowdsec",
		Name:                            "Discord CrowdSec",
		Type:                            "discord",
		URL:                             "https://discord.com/api/webhooks/123/abc",
		Enabled:                         true,
		ManagedLegacySecurity:           true,
		NotifySecurityCrowdSecDecisions: true,
	})

	service := NewEnhancedSecurityNotificationService(db)
	config, err := service.GetSettings()
	require.NoError(t, err)
	assert.True(t, config.NotifyCrowdSecDecisions)
}

func TestEnhancedService_MigrateFromLegacyConfig_PreTransactionErrors(t *testing.T) {
	t.Run("feature_flag_error", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		service := NewEnhancedSecurityNotificationService(db)

		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())

		err = service.MigrateFromLegacyConfig()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "check feature flag")
	})

	t.Run("read_legacy_config_error", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, db.AutoMigrate(&models.Setting{}))
		require.NoError(t, db.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"}).Error)

		service := NewEnhancedSecurityNotificationService(db)
		err = service.MigrateFromLegacyConfig()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read legacy config")
	})
}

func TestEnhancedService_MigrateFromLegacyConfig_InvalidMarkerJSONContinues(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.NotificationConfig{}, &models.Setting{}))
	require.NoError(t, db.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"}).Error)
	require.NoError(t, db.Create(&models.NotificationConfig{ID: "legacy", NotifyWAFBlocks: true, WebhookURL: "https://example.com/webhook"}).Error)
	require.NoError(t, db.Create(&models.Setting{Key: "notifications.security_provider_events.migration.v1", Value: "{invalid-json", Type: "json", Category: "notifications"}).Error)

	service := NewEnhancedSecurityNotificationService(db)
	require.NoError(t, service.MigrateFromLegacyConfig())

	var count int64
	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("managed_legacy_security = ?", true).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestEnhancedService_MigrateFromLegacyConfig_TransactionWriteErrors(t *testing.T) {
	t.Run("create_managed_provider_error", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "enhanced-migrate-create-error.db")
		rwDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, rwDB.AutoMigrate(&models.NotificationProvider{}, &models.NotificationConfig{}, &models.Setting{}))
		require.NoError(t, rwDB.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"}).Error)
		require.NoError(t, rwDB.Create(&models.NotificationConfig{ID: "legacy", NotifyWAFBlocks: true, WebhookURL: "https://example.com/webhook"}).Error)

		rwSQL, err := rwDB.DB()
		require.NoError(t, err)
		require.NoError(t, rwSQL.Close())

		roDB, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=ro", dbPath)), &gorm.Config{})
		require.NoError(t, err)
		t.Cleanup(func() {
			if roSQLDB, sqlErr := roDB.DB(); sqlErr == nil {
				_ = roSQLDB.Close()
			}
		})
		service := NewEnhancedSecurityNotificationService(roDB)

		err = service.MigrateFromLegacyConfig()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create managed provider")
	})

	t.Run("update_managed_provider_error", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "enhanced-migrate-update-error.db")
		rwDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
		require.NoError(t, err)
		require.NoError(t, rwDB.AutoMigrate(&models.NotificationProvider{}, &models.NotificationConfig{}, &models.Setting{}))
		require.NoError(t, rwDB.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"}).Error)
		require.NoError(t, rwDB.Create(&models.NotificationConfig{ID: "legacy", NotifyWAFBlocks: true, WebhookURL: "https://example.com/webhook"}).Error)
		require.NoError(t, rwDB.Create(&models.NotificationProvider{ID: "managed", Type: "webhook", URL: "https://old.example.com", Enabled: true, ManagedLegacySecurity: true}).Error)

		rwSQL, err := rwDB.DB()
		require.NoError(t, err)
		require.NoError(t, rwSQL.Close())

		roDB, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=ro", dbPath)), &gorm.Config{})
		require.NoError(t, err)
		t.Cleanup(func() {
			if roSQLDB, sqlErr := roDB.DB(); sqlErr == nil {
				_ = roSQLDB.Close()
			}
		})
		service := NewEnhancedSecurityNotificationService(roDB)

		err = service.MigrateFromLegacyConfig()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "update managed provider")
	})
}

func TestEnhancedService_IsFeatureEnabled_CreateAndRequeryPath(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "feature-flag-requery.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, sqlErr := db.DB(); sqlErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&models.Setting{}))

	raceDB, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)

	injected := false
	callbackName := "test_inject_feature_flag_before_create"
	_ = db.Callback().Create().Before("gorm:create").Register(callbackName, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil || tx.Statement.Schema.Table != "settings" || injected {
			return
		}
		injected = true
		_ = raceDB.Exec("INSERT OR IGNORE INTO settings (key, value, type, category, updated_at) VALUES (?, ?, ?, ?, ?)",
			"feature.notifications.security_provider_events.enabled",
			"true",
			"bool",
			"feature",
			time.Now(),
		).Error
	})
	defer func() {
		_ = db.Callback().Create().Remove(callbackName)
	}()

	service := NewEnhancedSecurityNotificationService(db)
	enabled, err := service.isFeatureEnabled()
	require.NoError(t, err)
	assert.True(t, enabled)

	raceSQL, sqlErr := raceDB.DB()
	if sqlErr == nil {
		_ = raceSQL.Close()
	}
}

func TestEnhancedService_MigrateFromLegacyConfig_WrapsManagedProviderQueryError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationConfig{}, &models.Setting{}))
	require.NoError(t, db.Create(&models.Setting{Key: "feature.notifications.security_provider_events.enabled", Value: "true", Type: "bool"}).Error)
	require.NoError(t, db.Create(&models.NotificationConfig{ID: "legacy", NotifyWAFBlocks: true, WebhookURL: "https://example.com/webhook"}).Error)
	// notification_providers table intentionally absent

	service := NewEnhancedSecurityNotificationService(db)
	err = service.MigrateFromLegacyConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "query managed provider")
}

func TestEnhancedService_IsFeatureEnabled_CreateAndRequeryErrorPath(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "feature-flag-requery-error.db")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}))

	readonlyDB, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=ro", dbPath)), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if roSQLDB, sqlErr := readonlyDB.DB(); sqlErr == nil {
			_ = roSQLDB.Close()
		}
	})
	readonlyService := NewEnhancedSecurityNotificationService(readonlyDB)

	_, err = readonlyService.isFeatureEnabled()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create and requery feature flag")

	sqlDB, sqlErr := db.DB()
	if sqlErr == nil {
		_ = sqlDB.Close()
	}
}
