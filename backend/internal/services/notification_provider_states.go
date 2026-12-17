package services

import (
	"context"
	"fmt"
	"time"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
	"gorm.io/gorm"
)

const (
	// startUpDisableMigrationError is the migration_error the start-up disable stored on every provider it
	// disabled. The repair pass matches it exactly; any other text is left alone.
	startUpDisableMigrationError = "provider type not supported in discord-only rollout; delete and recreate as discord provider"
	// unsupportedProviderTypeText is stored on a provider whose type Charon cannot send to.
	unsupportedProviderTypeText = "provider type is not supported"
	// startUpRepairLogMessage is logged at warn level for each provider the repair pass switches on.
	startUpRepairLogMessage = "Notification provider enabled by the start-up check; review it on the Notifications page"
	// startUpDisableWindow is how close updated_at must be to last_migrated_at for a row to count as not
	// edited since the start-up disable disabled it. Any later edit moves updated_at past this window.
	startUpDisableWindow = 2 * time.Second
)

// ReconcileNotificationProviderStates records which providers the running version can send to.
// A provider of a supported type keeps its enabled setting. A provider of an unsupported type is disabled
// and marked deprecated. Rows the start-up disable disabled and that were not edited
// afterwards are switched back on. Safe to run at every start and after a live restore.
func ReconcileNotificationProviderStates(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var providers []models.NotificationProvider
		if err := tx.Find(&providers).Error; err != nil {
			return fmt.Errorf("failed to fetch notification providers for migration: %w", err)
		}

		logger.Log().WithField("provider_count", len(providers)).Info("Reconciling notification provider states")

		now := time.Now()
		for _, provider := range providers {
			updates, repaired := reconcileProviderUpdates(provider, now)
			if updates == nil {
				continue
			}

			// Preserve legacy_url if URL is being set but legacy_url is empty (audit field)
			if provider.LegacyURL == "" && provider.URL != "" {
				updates["legacy_url"] = provider.URL
			}

			if err := tx.Model(&models.NotificationProvider{}).
				Where("id = ?", provider.ID).
				Updates(updates).Error; err != nil {
				return fmt.Errorf("failed to migrate notification provider (id=%s, name=%q, type=%q): %w",
					provider.ID, util.SanitizeForLog(provider.Name), provider.Type, err)
			}

			entry := logger.Log().WithField("provider_id", provider.ID).WithField("provider_type", provider.Type)
			if repaired {
				entry.Warn(startUpRepairLogMessage)
				continue
			}
			entry.WithField("migration_state", updates["migration_state"]).
				WithField("enabled", provider.Enabled).
				Info("Reconciled notification provider state")
		}

		logger.Log().Info("Notification provider state reconciliation completed successfully")
		return nil
	})
}

// reconcileProviderUpdates returns the column updates for one provider, or nil when the row needs none.
// The second result reports whether the row is one the start-up disable disabled and this pass switches on.
func reconcileProviderUpdates(provider models.NotificationProvider, now time.Time) (map[string]any, bool) {
	if isSupportedNotificationProviderType(provider.Type) {
		if provider.MigrationState == "deprecated" && provider.MigrationError == startUpDisableMigrationError {
			return repairStartUpDisable(provider, now)
		}
		if provider.MigrationState == "migrated" {
			return nil, false
		}
		return map[string]any{
			"engine":           "notify_v1",
			"migration_state":  "migrated",
			"migration_error":  "",
			"last_migrated_at": now,
		}, false
	}

	// Terminal rows are not rewritten.
	if provider.MigrationState == "migrated" || provider.MigrationState == "deprecated" {
		return nil, false
	}
	return map[string]any{
		"migration_state":  "deprecated",
		"migration_error":  unsupportedProviderTypeText,
		"enabled":          false,
		"last_migrated_at": now,
	}, false
}

// repairStartUpDisable handles a supported-type row that the start-up disable marked deprecated. A row it
// disabled and nobody edited since is switched on. A row that is already enabled only has its state normalised.
func repairStartUpDisable(provider models.NotificationProvider, now time.Time) (map[string]any, bool) {
	updates := map[string]any{
		"engine":          "notify_v1",
		"migration_state": "migrated",
		"migration_error": "",
	}
	if provider.Enabled {
		return updates, false
	}
	if provider.LastMigratedAt == nil || absDuration(provider.UpdatedAt.Sub(*provider.LastMigratedAt)) > startUpDisableWindow {
		return updates, false
	}
	updates["enabled"] = true
	updates["last_migrated_at"] = now
	return updates, true
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
