package services

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

// A row of a type this build does not support, already reconciled to "migrated" by an earlier build
// (the usual state after a downgrade and re-upgrade, or a restart on a build that knew the type).
// Reconciliation must leave it alone, dispatch must never select it, and it must not count towards
// security-event subscriptions.
func TestReconcile_UnsupportedMigratedRowIsLeftAloneAndNeverReceivesEvents(t *testing.T) {
	db := setupNotificationTestDB(t)
	migratedAt := time.Now().Add(-time.Hour)
	provider := models.NotificationProvider{
		Name:                    "Future provider",
		Type:                    "futuretype",
		URL:                     "https://future.example.test/hook",
		Enabled:                 true,
		Template:                "minimal",
		MigrationState:          "migrated",
		Engine:                  "notify_v1",
		LastMigratedAt:          &migratedAt,
		NotifySecurityWAFBlocks: true,
		NotifyProxyHosts:        true,
	}
	require.NoError(t, db.Create(&provider).Error)
	before := loadProviderForStates(t, db, provider.ID)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	after := loadProviderForStates(t, db, provider.ID)
	assert.Equal(t, "migrated", after.MigrationState)
	assert.True(t, after.Enabled, "an enabled unsupported row keeps its setting")
	assert.Equal(t, before.MigrationError, after.MigrationError)
	assert.Equal(t, before.Engine, after.Engine)
	assert.Equal(t, before.UpdatedAt, after.UpdatedAt, "reconcile must not write the row")

	svc := NewNotificationService(db, nil)
	assert.False(t, svc.providerReceives(after, NotificationEventSecurityWAF), "dispatch never selects an unsupported type")

	subscriptions, err := svc.SecurityEventSubscriptions()
	require.NoError(t, err)
	assert.False(t, subscriptions.WAF, "an unsupported row does not count towards security-event subscriptions")
}

// Companion to the case above: a row created and never reconciled is marked deprecated and disabled.
func TestReconcile_UnsupportedUnreconciledRowIsDeprecatedAndDisabled(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := models.NotificationProvider{
		Name: "Future provider", Type: "futuretype", URL: "https://future.example.test/hook",
		Enabled: true, Template: "minimal", NotifySecurityWAFBlocks: true,
	}
	require.NoError(t, db.Create(&provider).Error)

	require.NoError(t, ReconcileNotificationProviderStates(context.Background(), db))

	after := loadProviderForStates(t, db, provider.ID)
	assert.Equal(t, "deprecated", after.MigrationState)
	assert.False(t, after.Enabled)
	assert.Equal(t, unsupportedProviderTypeText, after.MigrationError)
}
