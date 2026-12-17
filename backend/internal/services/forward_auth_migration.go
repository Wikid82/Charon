package services

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
)

// ForwardAuthLegacyResetMarker is the settings row that records the one-time legacy flag reset. Its value is "done".
const ForwardAuthLegacyResetMarker = "migration.forward_auth_legacy_reset_v1"

// ForwardAuthLegacyResetAction is the SecurityAudit action of each flag the reset turns off.
const ForwardAuthLegacyResetAction = "forward_auth_legacy_reset"

// forwardAuthAuditCategory is the SecurityAudit event category of the gateway rows.
const forwardAuthAuditCategory = "forward_auth"

// ResetLegacyForwardAuthFlags turns off forward_auth_enabled on every proxy host that still has it set, once per
// database. Earlier builds stored the flag without giving any protection, so the stored state is reset to match what
// Charon enforces. Each changed host gets a Warn log line and a SecurityAudit row, so the administrator can see what
// changed. The reset, the audit rows and the marker are written in one write-locked transaction. Once the marker
// exists the function changes nothing. It returns the number of hosts changed.
func ResetLegacyForwardAuthFlags(db *gorm.DB) (int, error) {
	var changed []models.ProxyHost
	err := WithWriteLock(db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		done, err := settingPresent(tx, ForwardAuthLegacyResetMarker)
		if err != nil || done {
			return err
		}
		if err := tx.Where("forward_auth_enabled = ?", true).Find(&changed).Error; err != nil {
			return fmt.Errorf("find legacy gateway hosts: %w", err)
		}
		for _, host := range changed {
			if err := tx.Model(&models.ProxyHost{}).Where("id = ?", host.ID).Update("forward_auth_enabled", false).Error; err != nil {
				return fmt.Errorf("reset gateway flag on host %s: %w", host.UUID, err)
			}
			id := host.ID
			audit := models.SecurityAudit{
				UUID:          uuid.NewString(),
				Actor:         "system",
				Action:        ForwardAuthLegacyResetAction,
				EventCategory: forwardAuthAuditCategory,
				ResourceID:    &id,
				ResourceUUID:  host.UUID,
				Details:       "Sign-in gateway flag turned off by upgrade: it was never enforced, so it is reset until the gateway is set up",
			}
			if err := tx.Create(&audit).Error; err != nil {
				return fmt.Errorf("audit gateway flag reset on host %s: %w", host.UUID, err)
			}
		}
		return writeSettingRow(tx, ForwardAuthLegacyResetMarker, "done", "migration")
	})
	if err != nil {
		return 0, fmt.Errorf("reset legacy sign-in gateway flags: %w", err)
	}
	for _, host := range changed {
		logger.Log().
			WithField("host_uuid", host.UUID).
			WithField("host", util.SanitizeForLog(host.Name)).
			Warn("Sign-in gateway flag turned off: it was set before the gateway was enforced. Enable it again after setting up the gateway")
	}
	return len(changed), nil
}

// ForwardAuthLegacyResetFixup runs ResetLegacyForwardAuthFlags as a restore fix-up. A restored backup from before the
// reset carries the flags but not the marker, so the reset runs again.
func ForwardAuthLegacyResetFixup(ctx context.Context, db *gorm.DB) error {
	_, err := ResetLegacyForwardAuthFlags(db.WithContext(ctx))
	return err
}

// settingPresent reports whether a settings row with the given key exists.
func settingPresent(tx *gorm.DB, key string) (bool, error) {
	var n int64
	if err := tx.Model(&models.Setting{}).Where("key = ?", key).Count(&n).Error; err != nil {
		return false, fmt.Errorf("read setting %s: %w", key, err)
	}
	return n > 0, nil
}
