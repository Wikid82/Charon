package services

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/util"
)

// seedLegacyInvite stores a pending invitee whose token sits in the legacy column, as rows written before
// invite tokens were hashed do.
func seedLegacyInvite(t *testing.T, db *gorm.DB, email, token string) *models.User {
	t.Helper()
	expires := time.Now().Add(time.Hour)
	user := models.User{
		UUID:              uuid.New().String(),
		APIKey:            uuid.New().String(),
		Email:             email,
		Role:              models.RoleUser,
		LegacyInviteToken: token,
		InviteExpires:     &expires,
		InviteStatus:      models.InviteStatusPending,
	}
	require.NoError(t, db.Create(&user).Error)
	return &user
}

func TestHashLegacyInviteTokens_HashesPendingInviteAndKeepsLinkWorking(t *testing.T) {
	db := openInviteTestDB(t)
	const token = "legacy-token-fixture"
	user := seedLegacyInvite(t, db, "legacy-invitee@example.com", token)

	n, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	stored := reloadInviteUser(t, db, user.ID)
	assert.Equal(t, util.HashInviteToken(token), stored.InviteTokenHash)
	assert.Empty(t, stored.LegacyInviteToken)

	// The same link still validates after the move.
	found, lookupErr := newTestInviteService(db).Lookup(token)
	require.NoError(t, lookupErr)
	assert.Equal(t, user.ID, found.ID)
}

func TestHashLegacyInviteTokens_SecondRunChangesNothing(t *testing.T) {
	db := openInviteTestDB(t)
	seedLegacyInvite(t, db, "second-run@example.com", "legacy-token-second")

	_, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)

	n, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestHashLegacyInviteTokens_NoLegacyRowsIsNoop(t *testing.T) {
	db := openInviteTestDB(t)
	seedPendingInvite(t, db, "hashed-already@example.com", "hashed-token-fixture")

	n, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}

func TestHashLegacyInviteRow_SkipsRowChangedMeanwhile(t *testing.T) {
	db := openInviteTestDB(t)
	user := seedLegacyInvite(t, db, "changed-meanwhile@example.com", "legacy-token-current")

	// A token that does not match the row is skipped without an error and leaves the row alone.
	n, err := hashLegacyInviteRow(db, user.ID, "legacy-token-stale")
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	stored := reloadInviteUser(t, db, user.ID)
	assert.Equal(t, "legacy-token-current", stored.LegacyInviteToken)
	assert.Empty(t, stored.InviteTokenHash)
}

func TestHashLegacyInviteTokens_ReturnsErrorWhenDatabaseIsClosed(t *testing.T) {
	db := openInviteTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	n, err := HashLegacyInviteTokens(db)
	require.Error(t, err)
	assert.Equal(t, 0, n)
}

// legacyUserRow mirrors the users table as it stood before invite tokens were hashed: the legacy column and no
// invite_token_hash column.
type legacyUserRow struct {
	ID            uint `gorm:"primaryKey"`
	Email         string
	Enabled       bool
	InviteToken   string `gorm:"column:invite_token"`
	InviteExpires *time.Time
	InviteStatus  string
}

func (legacyUserRow) TableName() string { return "users" }

// TestHashLegacyInviteTokens_UpgradedDatabaseKeepsPendingLink mirrors an upgrade: a database written before hashing
// gains the new column through AutoMigrate, then the start-up backfill runs. The pending link must still validate.
func TestHashLegacyInviteTokens_UpgradedDatabaseKeepsPendingLink(t *testing.T) {
	db := openInviteTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.User{}))
	require.NoError(t, db.AutoMigrate(&legacyUserRow{}))

	const token = "upgraded-pending-token"
	expires := time.Now().Add(time.Hour)
	require.NoError(t, db.Create(&legacyUserRow{
		Email:         "upgraded@example.com",
		InviteToken:   token,
		InviteExpires: &expires,
		InviteStatus:  models.InviteStatusPending,
	}).Error)

	require.NoError(t, db.AutoMigrate(&models.User{}))
	require.True(t, db.Migrator().HasColumn(&models.User{}, "invite_token_hash"))

	n, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	found, lookupErr := newTestInviteService(db).Lookup(token)
	require.NoError(t, lookupErr)
	assert.Equal(t, "upgraded@example.com", found.Email)
}

func TestHashLegacyInviteTokens_ReturnsErrorWhenRowUpdateFails(t *testing.T) {
	db := openInviteTestDB(t)
	user := seedLegacyInvite(t, db, "update-fails@example.com", "legacy-token-update-fails")
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:refuse_user_update", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			_ = tx.AddError(errors.New("update refused by test"))
		}
	}))

	n, err := HashLegacyInviteTokens(db)
	require.Error(t, err)
	assert.Equal(t, 0, n)

	require.NoError(t, db.Callback().Update().Remove("test:refuse_user_update"))
	stored := reloadInviteUser(t, db, user.ID)
	assert.Equal(t, "legacy-token-update-fails", stored.LegacyInviteToken)
	assert.Empty(t, stored.InviteTokenHash)
}

// legacyInviteIndex is the index the previous release created on the legacy invite_token column.
const legacyInviteIndex = "idx_users_invite_token"

// openFileInviteDB opens a file-backed WAL database at a fixed path so the test can read the bytes SQLite writes.
func openFileInviteDB(t *testing.T) (db *gorm.DB, dbPath string) {
	var err error
	t.Helper()
	dbPath = filepath.Join(t.TempDir(), "invite-scrub.db")
	db, err = gorm.Open(sqlite.Open("file:"+dbPath+"?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)"), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&models.User{}))
	return db, dbPath
}

// databaseBytes returns the main database file and its WAL file concatenated. A missing WAL file contributes nothing.
func databaseBytes(t *testing.T, dbPath string) []byte {
	t.Helper()
	main, err := os.ReadFile(filepath.Clean(dbPath))
	require.NoError(t, err)
	wal, err := os.ReadFile(filepath.Clean(dbPath + "-wal"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		require.NoError(t, err)
	}
	return append(main, wal...)
}

func TestHashLegacyInviteTokens_RemovesRawTokenBytesFromDatabaseFile(t *testing.T) {
	db, dbPath := openFileInviteDB(t)
	const token = "legacy-token-file-scrub-probe-7f3a9c"
	// Neighbouring rows keep the table and index pages in use, as a populated invite table does.
	for i := 0; i < 12; i++ {
		if i == 6 {
			seedLegacyInvite(t, db, "scrub-probe@example.com", token)
		}
		seedLegacyInvite(t, db, fmt.Sprintf("scrub-neighbour-%d@example.com", i), fmt.Sprintf("legacy-token-neighbour-%02d-padding", i))
	}
	require.NoError(t, db.Exec("CREATE INDEX "+legacyInviteIndex+" ON users(invite_token)").Error)
	require.NoError(t, db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error)
	require.True(t, bytes.Contains(databaseBytes(t, dbPath), []byte(token)), "the raw token is written to the database file")

	n, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.Equal(t, 13, n)

	assert.False(t, bytes.Contains(databaseBytes(t, dbPath), []byte(token)), "the raw token bytes are scrubbed from the database file")
}

func TestHashLegacyInviteTokens_DropsLegacyTokenIndexAndIsIdempotent(t *testing.T) {
	db, _ := openFileInviteDB(t)
	seedLegacyInvite(t, db, "index-drop@example.com", "legacy-token-index-drop")
	require.NoError(t, db.Exec("CREATE INDEX "+legacyInviteIndex+" ON users(invite_token)").Error)

	_, err := HashLegacyInviteTokens(db)
	require.NoError(t, err)
	assert.False(t, db.Migrator().HasIndex(&models.User{}, legacyInviteIndex))

	_, err = HashLegacyInviteTokens(db)
	require.NoError(t, err, "a second run without the index succeeds")
}
