package services

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// seedLegacyAPIKeyUser stores a user whose key sits in the legacy api_key column under the old unique index,
// as rows written before API keys were hashed do.
func seedLegacyAPIKeyUser(t *testing.T, db *gorm.DB, email, legacyKey string) uint {
	t.Helper()
	user := models.User{UUID: uuid.NewString(), Email: email, Role: models.RoleUser, Enabled: true}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Exec("UPDATE users SET api_key = ? WHERE id = ?", legacyKey, user.ID).Error)
	return user.ID
}

// createLegacyAPIKeyIndex recreates the unique index the previous release built on api_key.
func createLegacyAPIKeyIndex(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_users_api_key ON users(api_key)").Error)
}

func legacyAPIKeyValue(t *testing.T, db *gorm.DB, id uint) *string {
	t.Helper()
	var value *string
	require.NoError(t, db.Raw("SELECT api_key FROM users WHERE id = ?", id).Scan(&value).Error)
	return value
}

func TestDiscardLegacyAPIKeys_DropsIndexAndNullsValues(t *testing.T) {
	db := openInviteTestDB(t)
	createLegacyAPIKeyIndex(t, db)
	first := seedLegacyAPIKeyUser(t, db, "legacy-key-one@example.com", uuid.NewString())
	second := seedLegacyAPIKeyUser(t, db, "legacy-key-two@example.com", uuid.NewString())
	require.True(t, db.Migrator().HasIndex(&models.User{}, "idx_users_api_key"))

	n, err := DiscardLegacyAPIKeys(db)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	assert.False(t, db.Migrator().HasIndex(&models.User{}, "idx_users_api_key"))
	assert.Nil(t, legacyAPIKeyValue(t, db, first))
	assert.Nil(t, legacyAPIKeyValue(t, db, second))
}

func TestDiscardLegacyAPIKeys_SecondRunChangesNothing(t *testing.T) {
	db := openInviteTestDB(t)
	createLegacyAPIKeyIndex(t, db)
	seedLegacyAPIKeyUser(t, db, "legacy-key-idem@example.com", uuid.NewString())

	_, err := DiscardLegacyAPIKeys(db)
	require.NoError(t, err)

	n, err := DiscardLegacyAPIKeys(db)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestDiscardLegacyAPIKeys_FreshDatabaseIsANoOp(t *testing.T) {
	db := openInviteTestDB(t)

	n, err := DiscardLegacyAPIKeys(db)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestDiscardLegacyAPIKeys_LeavesHashedKeysAlone(t *testing.T) {
	db := openInviteTestDB(t)
	createLegacyAPIKeyIndex(t, db)
	hash := sha256Hex("hashed-key-fixture")
	prefix := "charon_Ab3dE"
	user := models.User{UUID: uuid.NewString(), Email: "hashed-key-kept@example.com", Role: models.RoleUser, Enabled: true, APIKeyHash: &hash, APIKeyPrefix: prefix}
	require.NoError(t, db.Create(&user).Error)

	_, err := DiscardLegacyAPIKeys(db)
	require.NoError(t, err)

	stored := reloadAPIKeyUser(t, db, user.ID)
	require.NotNil(t, stored.APIKeyHash)
	assert.Equal(t, hash, *stored.APIKeyHash)
	assert.Equal(t, prefix, stored.APIKeyPrefix)
}

func TestDiscardLegacyAPIKeys_ReportsFailure(t *testing.T) {
	db := openInviteTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = DiscardLegacyAPIKeys(db)
	require.Error(t, err)
}

func TestDiscardLegacyAPIKeysFixup_IsIdempotentRestoreFixup(t *testing.T) {
	db := openInviteTestDB(t)
	createLegacyAPIKeyIndex(t, db)
	id := seedLegacyAPIKeyUser(t, db, "legacy-key-fixup@example.com", uuid.NewString())

	require.NoError(t, DiscardLegacyAPIKeysFixup(context.Background(), db))
	require.NoError(t, DiscardLegacyAPIKeysFixup(context.Background(), db))

	assert.Nil(t, legacyAPIKeyValue(t, db, id))
	assert.False(t, db.Migrator().HasIndex(&models.User{}, "idx_users_api_key"))
}
