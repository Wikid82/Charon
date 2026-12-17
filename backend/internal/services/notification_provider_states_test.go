package services

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// applyStartUpDisable writes the row update that the start-up disable issued for a provider
// it disabled. Using the same map keeps updated_at stamped by GORM, as it was in the field.
func applyStartUpDisable(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("id = ?", id).Updates(map[string]any{
		"migration_state":  "deprecated",
		"migration_error":  startUpDisableMigrationError,
		"enabled":          false,
		"last_migrated_at": time.Now(),
	}).Error)
}

func loadProviderForStates(t *testing.T, db *gorm.DB, id string) models.NotificationProvider {
	t.Helper()
	var p models.NotificationProvider
	require.NoError(t, db.First(&p, "id = ?", id).Error)
	return p
}

func TestReconcileNotificationProviderStates_SupportedTypesStayEnabled(t *testing.T) {
	db := setupNotificationTestDB(t)
	supported := []string{"discord", "email", "gotify", "webhook", "telegram", "slack", "pushover", "ntfy", "webpush"}
	for _, providerType := range supported {
		require.NoError(t, db.Create(&models.NotificationProvider{
			Name:    providerType + " provider",
			Type:    providerType,
			URL:     "https://example.com/" + providerType,
			Enabled: true,
		}).Error)
	}

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	var all []models.NotificationProvider
	require.NoError(t, db.Find(&all).Error)
	require.Len(t, all, len(supported))
	for _, p := range all {
		assert.Equal(t, "migrated", p.MigrationState, "%s should be migrated", p.Type)
		assert.Equal(t, "notify_v1", p.Engine, "%s should use the notify engine", p.Type)
		assert.Empty(t, p.MigrationError, "%s should have no migration error", p.Type)
		assert.True(t, p.Enabled, "%s should stay enabled", p.Type)
		assert.NotNil(t, p.LastMigratedAt, "%s should have a migration timestamp", p.Type)
	}
}

func TestReconcileNotificationProviderStates_SupportedTypeKeepsDisabledChoice(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: false}
	require.NoError(t, db.Create(&provider).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	updated := loadProviderForStates(t, db, provider.ID)
	assert.Equal(t, "migrated", updated.MigrationState)
	assert.False(t, updated.Enabled, "a provider the administrator disabled stays disabled")
}

func TestReconcileNotificationProviderStates_UnsupportedTypeIsDisabled(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Legacy SMS", Type: "legacy_sms", URL: "sms://token@user", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	updated := loadProviderForStates(t, db, provider.ID)
	assert.Equal(t, "deprecated", updated.MigrationState)
	assert.False(t, updated.Enabled)
	assert.Equal(t, unsupportedProviderTypeText, updated.MigrationError)
	assert.NotNil(t, updated.LastMigratedAt)
}

func TestReconcileNotificationProviderStates_ProvidersCreatedAtRuntimeStayEnabled(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)

	gotify := &models.NotificationProvider{Name: "Runtime Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, svc.CreateProvider(gotify))
	webPush, err := svc.ProvisionWebPush("Runtime Browser Push", "mailto:ops@example.com")
	require.NoError(t, err)

	// Two starts against the same database.
	require.NoError(t, svc.EnsureNotifyOnlyProviderMigration(context.Background()))
	require.NoError(t, svc.EnsureNotifyOnlyProviderMigration(context.Background()))

	for _, id := range []string{gotify.ID, webPush.ID} {
		p := loadProviderForStates(t, db, id)
		assert.Equal(t, "migrated", p.MigrationState, "%s should be migrated", p.Type)
		assert.True(t, p.Enabled, "%s should stay enabled across starts", p.Type)
	}
}

func TestReconcileNotificationProviderStates_RestartOnFileDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "restart.db")

	first, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, first.AutoMigrate(&models.NotificationProvider{}))
	svc := NewNotificationService(first, nil)
	gotify := &models.NotificationProvider{Name: "Restart Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, svc.CreateProvider(gotify))
	require.NoError(t, svc.EnsureNotifyOnlyProviderMigration(context.Background()))
	sqlFirst, err := first.DB()
	require.NoError(t, err)
	require.NoError(t, sqlFirst.Close())

	second, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlSecond, err := second.DB(); err == nil {
			_ = sqlSecond.Close()
		}
	})
	require.NoError(t, NewNotificationService(second, nil).EnsureNotifyOnlyProviderMigration(context.Background()))

	p := loadProviderForStates(t, second, gotify.ID)
	assert.True(t, p.Enabled, "provider should stay enabled after a restart")
	assert.Equal(t, "migrated", p.MigrationState)
}

func TestReconcileNotificationProviderStates_RowsSwitchedOffByStartUpAreSwitchedBackOn(t *testing.T) {
	db := setupNotificationTestDB(t)
	for _, providerType := range []string{"gotify", "webhook", "telegram"} {
		provider := models.NotificationProvider{Name: providerType, Type: providerType, URL: "https://example.com/" + providerType, Enabled: true}
		require.NoError(t, db.Create(&provider).Error)
		applyStartUpDisable(t, db, provider.ID)

		require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

		p := loadProviderForStates(t, db, provider.ID)
		assert.True(t, p.Enabled, "%s switched off by the start-up check should be enabled again", providerType)
		assert.Equal(t, "migrated", p.MigrationState)
		assert.Equal(t, "notify_v1", p.Engine)
		assert.Empty(t, p.MigrationError)
	}
}

func TestReconcileNotificationProviderStates_GORMStampsUpdatedAtOnStartUpUpdates(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	applyStartUpDisable(t, db, provider.ID)

	p := loadProviderForStates(t, db, provider.ID)
	require.NotNil(t, p.LastMigratedAt)
	assert.WithinDuration(t, *p.LastMigratedAt, p.UpdatedAt, startUpDisableWindow,
		"GORM must stamp updated_at on the start-up update so the repair can tell it from a later edit")
}

func TestReconcileNotificationProviderStates_RowsEditedAfterwardKeepTheirSetting(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	provider := models.NotificationProvider{Name: "Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	applyStartUpDisable(t, db, provider.ID)

	// Simulate an edit made well after the start-up check: move last_migrated_at outside the repair window.
	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("id = ?", provider.ID).
		Update("last_migrated_at", time.Now().Add(-time.Hour)).Error)
	edited := loadProviderForStates(t, db, provider.ID)
	edited.Enabled = false
	require.NoError(t, svc.UpdateProvider(&edited))

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	p := loadProviderForStates(t, db, provider.ID)
	assert.False(t, p.Enabled, "an edited provider keeps the setting the administrator chose")
	assert.Equal(t, "migrated", p.MigrationState)
}

func TestReconcileNotificationProviderStates_RowsReEnabledByHandAreNormalised(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	applyStartUpDisable(t, db, provider.ID)
	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("id = ?", provider.ID).Update("enabled", true).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	p := loadProviderForStates(t, db, provider.ID)
	assert.True(t, p.Enabled, "a provider enabled by hand keeps its setting")
	assert.Equal(t, "migrated", p.MigrationState)
	assert.Equal(t, "notify_v1", p.Engine)
	assert.Empty(t, p.MigrationError)
}

func TestReconcileNotificationProviderStates_UnsupportedDeprecatedRowsStayOff(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Legacy SMS", Type: "legacy_sms", URL: "sms://token@user", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))
	before := loadProviderForStates(t, db, provider.ID)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	after := loadProviderForStates(t, db, provider.ID)
	assert.Equal(t, "deprecated", after.MigrationState)
	assert.False(t, after.Enabled)
	assert.Equal(t, before.LastMigratedAt.UTC(), after.LastMigratedAt.UTC(), "a terminal row is not rewritten")
}

// TestReconcileNotificationProviderStates_ProviderDisabledByAdminBeforeStartUpIsEnabledByRepair pins the
// accepted trade-off of the repair: an administrator-disabled provider that the start-up disable then wrote is
// indistinguishable from one it switched off by mistake, so the repair switches it on and logs a warning.
func TestReconcileNotificationProviderStates_ProviderDisabledByAdminBeforeStartUpIsEnabledByRepair(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	hook := logtest.NewLocal(logger.Log().Logger)
	t.Cleanup(hook.Reset)

	provider := &models.NotificationProvider{Name: "Admin Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, svc.CreateProvider(provider))
	provider.Enabled = false
	require.NoError(t, svc.UpdateProvider(provider))
	applyStartUpDisable(t, db, provider.ID)

	require.NoError(t, svc.EnsureNotifyOnlyProviderMigration(context.Background()))

	p := loadProviderForStates(t, db, provider.ID)
	assert.True(t, p.Enabled, "the repair cannot tell this row from one disabled by the start-up disable")
	assert.Equal(t, "migrated", p.MigrationState)

	found := false
	for _, entry := range hook.AllEntries() {
		if entry.Level == logrus.WarnLevel && entry.Message == startUpRepairLogMessage {
			found = true
		}
	}
	assert.True(t, found, "each repaired row is logged at warn level")
}

func TestReconcileNotificationProviderStates_IsIdempotent(t *testing.T) {
	db := setupNotificationTestDB(t)
	gotify := models.NotificationProvider{Name: "Gotify", Type: "gotify", URL: "https://gotify.example.com/message", Enabled: true}
	require.NoError(t, db.Create(&gotify).Error)
	applyStartUpDisable(t, db, gotify.ID)
	require.NoError(t, db.Create(&models.NotificationProvider{Name: "Legacy SMS", Type: "legacy_sms", URL: "sms://token@user", Enabled: true}).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))
	firstPass := loadProviderForStates(t, db, gotify.ID)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))
	secondPass := loadProviderForStates(t, db, gotify.ID)

	assert.Equal(t, firstPass.Enabled, secondPass.Enabled)
	assert.Equal(t, firstPass.MigrationState, secondPass.MigrationState)
	assert.Equal(t, firstPass.LastMigratedAt.UTC(), secondPass.LastMigratedAt.UTC(), "a reconciled row is not rewritten")
}

func TestReconcileNotificationProviderStates_PreservesLegacyURL(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{Name: "Webhook", Type: "webhook", URL: "https://example.com/webhook", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	assert.Equal(t, "https://example.com/webhook", loadProviderForStates(t, db, provider.ID).LegacyURL)
}
