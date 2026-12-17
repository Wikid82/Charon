package services

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/models"
)

// legacyAPIKeyIndex is the unique index the previous release built on the plaintext api_key column. No model tag
// recreates it, so the discard drops it.
const legacyAPIKeyIndex = "idx_users_api_key" // #nosec G101 -- index name, not a credential

// DiscardLegacyAPIKeys clears every plaintext key left in the legacy api_key column and drops the index on it.
// The previous release stored keys there in plaintext, but they were never shown in full and no request ever
// accepted them, so nothing can depend on them. They are discarded rather than hashed. It is idempotent: once the
// column is NULL and the index is gone, a later run changes nothing. The writes run under
// database.WithSecureDelete, so the old key bytes do not survive in free pages. It returns how many keys it cleared.
func DiscardLegacyAPIKeys(db *gorm.DB) (int, error) {
	cleared := 0
	err := database.WithSecureDelete(db, func(conn *gorm.DB) error {
		if err := dropLegacyAPIKeyIndex(conn); err != nil {
			return err
		}
		// The write runs in an explicit transaction, as hashLegacyInviteRow does. A bare Update on the pinned
		// connection left it held, and the WAL checkpoint that follows then waited forever for a second one.
		return conn.Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&models.User{}).Where("api_key IS NOT NULL").Update("api_key", nil)
			if res.Error != nil {
				return fmt.Errorf("clearing legacy api key values: %w", res.Error)
			}
			cleared = int(res.RowsAffected)
			return nil
		})
	})
	if err != nil {
		return 0, fmt.Errorf("discard legacy api keys: %w", err)
	}
	return cleared, nil
}

// DiscardLegacyAPIKeysFixup is the restore fix-up for DiscardLegacyAPIKeys. A backup taken before the discard holds
// plaintext keys that a restore brings back, so the fix-up clears them again.
func DiscardLegacyAPIKeysFixup(ctx context.Context, db *gorm.DB) error {
	_, err := DiscardLegacyAPIKeys(db.WithContext(ctx))
	return err
}

// dropLegacyAPIKeyIndex removes the legacy index when it is present. HasIndex keeps later runs a no-op.
func dropLegacyAPIKeyIndex(conn *gorm.DB) error {
	migrator := conn.Migrator()
	if !migrator.HasIndex(&models.User{}, legacyAPIKeyIndex) {
		return nil
	}
	if err := migrator.DropIndex(&models.User{}, legacyAPIKeyIndex); err != nil {
		return fmt.Errorf("dropping legacy api key index: %w", err)
	}
	return nil
}
