package services

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
)

// legacyInviteTokenIndex is the index the previous release built on the legacy invite_token column. No model tag
// recreates it, so the backfill drops it.
const legacyInviteTokenIndex = "idx_users_invite_token"

// HashLegacyInviteTokens moves invite tokens still held in the legacy column into invite_token_hash and
// clears the legacy value. It runs at start-up so pending invites written with the legacy column keep their links. It is
// idempotent: a hashed row has an empty legacy column and is not selected again. It also drops the legacy token
// index. The writes run under database.WithSecureDelete, so the old token bytes do not survive in free pages.
// It returns how many rows it hashed.
func HashLegacyInviteTokens(db *gorm.DB) (int, error) {
	var rows []models.User
	if err := db.Model(&models.User{}).Select("id", "invite_token").Where("invite_token <> ?", "").Find(&rows).Error; err != nil {
		return 0, fmt.Errorf("list legacy invite tokens: %w", err)
	}

	hashed := 0
	err := database.WithSecureDelete(db, func(conn *gorm.DB) error {
		for _, row := range rows {
			n, err := hashLegacyInviteRow(conn, row.ID, row.LegacyInviteToken)
			if err != nil {
				return err
			}
			hashed += n
		}
		return dropLegacyInviteTokenIndex(conn)
	})
	return hashed, err
}

// hashLegacyInviteRow stores the hash of one legacy token and clears the legacy value in a single transaction. The
// update matches only while the row still holds that value, so a row changed since it was read is skipped
// and reports 0 rows.
func hashLegacyInviteRow(db *gorm.DB, id uint, token string) (int, error) {
	var affected int64
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.User{}).
			Where("id = ? AND invite_token = ?", id, token).
			Updates(map[string]any{
				"invite_token_hash": util.HashInviteToken(token),
				"invite_token":      "",
			})
		if res.Error != nil {
			return res.Error
		}
		affected = res.RowsAffected
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("hash legacy invite token for user %d: %w", id, err)
	}
	return int(affected), nil
}

// dropLegacyInviteTokenIndex removes the legacy token index when it is present. HasIndex keeps later runs a no-op.
func dropLegacyInviteTokenIndex(conn *gorm.DB) error {
	migrator := conn.Migrator()
	if !migrator.HasIndex(&models.User{}, legacyInviteTokenIndex) {
		return nil
	}
	if err := migrator.DropIndex(&models.User{}, legacyInviteTokenIndex); err != nil {
		return fmt.Errorf("dropping legacy invite token index: %w", err)
	}
	return nil
}
