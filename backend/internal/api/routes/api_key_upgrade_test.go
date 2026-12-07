package routes

import (
	"context"
	"fmt"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
)

// openUpgradeFixtureDB opens a file database with foreign keys enforced, the way the server opens it.
func openUpgradeFixtureDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s/upgrade.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)", t.TempDir())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// seedLegacyAPIKeyFixture builds the state a previous release left behind: users holding UUID keys in api_key
// under the old unique index, with a proxy host and a user_permitted_hosts row that must survive the upgrade.
// The schema is the current one, which is a superset of the old columns; only the old index is added by hand.
func seedLegacyAPIKeyFixture(t *testing.T, db *gorm.DB) (userIDs []uint, uuidsByID, emailsByID map[uint]string) {
	t.Helper()
	require.NoError(t, MigrateSchema(db))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX idx_users_api_key ON users(api_key)").Error)

	uuidsByID = map[uint]string{}
	emailsByID = map[uint]string{}
	for i := range 3 {
		user := models.User{
			UUID:    uuid.NewString(),
			Email:   fmt.Sprintf("upgrade-user-%d@example.com", i),
			Name:    fmt.Sprintf("Upgrade User %d", i),
			Role:    models.RoleUser,
			Enabled: true,
		}
		require.NoError(t, db.Create(&user).Error)
		require.NoError(t, db.Exec("UPDATE users SET api_key = ? WHERE id = ?", uuid.NewString(), user.ID).Error)
		userIDs = append(userIDs, user.ID)
		uuidsByID[user.ID] = user.UUID
		emailsByID[user.ID] = user.Email
	}

	host := models.ProxyHost{UUID: uuid.NewString(), Name: "upgrade-host", DomainNames: "upgrade.example.com", ForwardHost: "10.0.0.5", ForwardPort: 8080, ForwardScheme: "http"}
	require.NoError(t, db.Create(&host).Error)
	require.NoError(t, db.Exec("INSERT INTO user_permitted_hosts (user_id, proxy_host_id) VALUES (?, ?)", userIDs[0], host.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO user_permitted_hosts (user_id, proxy_host_id) VALUES (?, ?)", userIDs[1], host.ID).Error)
	return userIDs, uuidsByID, emailsByID
}

func TestAPIKeyUpgrade_MigratesCleanlyAndKeepsRows(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openUpgradeFixtureDB(t)
	userIDs, uuidsByID, emailsByID := seedLegacyAPIKeyFixture(t, db)

	var usersBefore, joinsBefore int64
	require.NoError(t, db.Model(&models.User{}).Count(&usersBefore).Error)
	require.NoError(t, db.Table("user_permitted_hosts").Count(&joinsBefore).Error)

	// The same order the server uses at start-up: schema first, then the legacy key discard.
	require.NoError(t, MigrateSchema(db))
	discarded, err := services.DiscardLegacyAPIKeys(db)
	require.NoError(t, err)
	assert.Equal(t, len(userIDs), discarded)

	var usersAfter, joinsAfter int64
	require.NoError(t, db.Model(&models.User{}).Count(&usersAfter).Error)
	require.NoError(t, db.Table("user_permitted_hosts").Count(&joinsAfter).Error)
	assert.Equal(t, usersBefore, usersAfter, "user row count changed")
	assert.Equal(t, joinsBefore, joinsAfter, "user_permitted_hosts row count changed")

	for _, id := range userIDs {
		var user models.User
		require.NoError(t, db.First(&user, id).Error)
		assert.Equal(t, uuidsByID[id], user.UUID, "uuid changed for user %d", id)
		assert.Equal(t, emailsByID[id], user.Email, "email changed for user %d", id)
		assert.Nil(t, user.LegacyAPIKey)
		assert.Nil(t, user.APIKeyHash)
	}

	var joined int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM user_permitted_hosts j
		JOIN users u ON u.id = j.user_id JOIN proxy_hosts h ON h.id = j.proxy_host_id`).Scan(&joined).Error)
	assert.Equal(t, joinsAfter, joined, "user_permitted_hosts rows reference missing users or hosts")

	var violations []map[string]any
	require.NoError(t, db.Raw("PRAGMA foreign_key_check").Scan(&violations).Error)
	assert.Empty(t, violations)

	var integrity string
	require.NoError(t, db.Raw("PRAGMA integrity_check").Scan(&integrity).Error)
	assert.Equal(t, "ok", integrity)
}

func TestRegister_DiscardsLegacyAPIKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.User{}))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX idx_users_api_key ON users(api_key)").Error)
	user := models.User{UUID: uuid.NewString(), Email: "register-legacy-key@example.com", Role: models.RoleUser, Enabled: true}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Exec("UPDATE users SET api_key = ? WHERE id = ?", uuid.NewString(), user.ID).Error)

	require.NoError(t, Register(context.Background(), gin.New(), db, config.Config{JWTSecret: "test-secret"}))

	var stored models.User
	require.NoError(t, db.First(&stored, user.ID).Error)
	assert.Nil(t, stored.LegacyAPIKey)
	assert.False(t, db.Migrator().HasIndex(&models.User{}, "idx_users_api_key"))
}
