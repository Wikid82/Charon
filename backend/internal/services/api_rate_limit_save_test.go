package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

func setupAPIRateLimitDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityAudit{}))
	return db
}

func rateLimitIntPtr(v int) *int { return &v }

func settingValues(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	var rows []models.Setting
	require.NoError(t, db.Find(&rows).Error)
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Key] = row.Value
	}
	return out
}

func TestSaveAPIRateLimit_WritesAllValuesAndAudits(t *testing.T) {
	db := setupAPIRateLimitDB(t)

	err := SaveAPIRateLimit(db, APIRateLimitUpdate{Requests: rateLimitIntPtr(120), WindowSec: rateLimitIntPtr(60), Burst: rateLimitIntPtr(30)}, "user:7")
	require.NoError(t, err)

	assert.Equal(t, map[string]string{
		models.SecurityRateLimitRequestsSettingKey: "120",
		models.SecurityRateLimitWindowSettingKey:   "60",
		models.SecurityRateLimitBurstSettingKey:    "30",
	}, settingValues(t, db))

	var setting models.Setting
	require.NoError(t, db.Where("key = ?", models.SecurityRateLimitBurstSettingKey).First(&setting).Error)
	assert.Equal(t, "security", setting.Category)

	var audits []models.SecurityAudit
	require.NoError(t, db.Find(&audits).Error)
	require.Len(t, audits, 1)
	assert.Equal(t, "user:7", audits[0].Actor)
	assert.Equal(t, "update_api_rate_limit", audits[0].Action)
	assert.Equal(t, "requests=120 window_sec=60 burst=30", audits[0].Details)
}

func TestSaveAPIRateLimit_ClearDeletesSettingAndKeepsOthers(t *testing.T) {
	db := setupAPIRateLimitDB(t)
	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{Requests: rateLimitIntPtr(120), Burst: rateLimitIntPtr(30)}, "user:1"))

	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{Clear: []string{models.SecurityRateLimitBurstSettingKey}}, "user:1"))

	assert.Equal(t, map[string]string{models.SecurityRateLimitRequestsSettingKey: "120"}, settingValues(t, db))
}

func TestSaveAPIRateLimit_NilValueLeavesKeyUnchanged(t *testing.T) {
	db := setupAPIRateLimitDB(t)
	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{Requests: rateLimitIntPtr(120), Burst: rateLimitIntPtr(30)}, "user:1"))

	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{WindowSec: rateLimitIntPtr(90)}, "user:1"))

	assert.Equal(t, "120", settingValues(t, db)[models.SecurityRateLimitRequestsSettingKey])
	assert.Equal(t, "30", settingValues(t, db)[models.SecurityRateLimitBurstSettingKey])
	assert.Equal(t, "90", settingValues(t, db)[models.SecurityRateLimitWindowSettingKey])
}

func TestSaveAPIRateLimit_EmptyUpdateWritesNothing(t *testing.T) {
	db := setupAPIRateLimitDB(t)

	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{}, "user:1"))

	assert.Empty(t, settingValues(t, db))
	var audits int64
	require.NoError(t, db.Model(&models.SecurityAudit{}).Count(&audits).Error)
	assert.Zero(t, audits)
}

func TestSaveAPIRateLimit_RejectsOutOfBoundsWithoutPartialWrite(t *testing.T) {
	cases := []struct {
		name   string
		update APIRateLimitUpdate
	}{
		{"requests above maximum", APIRateLimitUpdate{Requests: rateLimitIntPtr(120), WindowSec: rateLimitIntPtr(MaxRateLimitWindowSec + 1)}},
		{"requests zero", APIRateLimitUpdate{Requests: rateLimitIntPtr(0)}},
		{"burst above maximum", APIRateLimitUpdate{Burst: rateLimitIntPtr(MaxRateLimitBurst + 1)}},
		{"window zero", APIRateLimitUpdate{WindowSec: rateLimitIntPtr(0)}},
		{"clear of unknown key", APIRateLimitUpdate{Clear: []string{"security.rate_limit.enabled"}}},
		{"set and clear the same key", APIRateLimitUpdate{Burst: rateLimitIntPtr(5), Clear: []string{models.SecurityRateLimitBurstSettingKey}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupAPIRateLimitDB(t)
			err := SaveAPIRateLimit(db, tc.update, "user:1")
			require.ErrorIs(t, err, ErrInvalidAPIRateLimit)
			assert.Empty(t, settingValues(t, db))
		})
	}
}

func TestSaveAPIRateLimit_StorageFailureIsReturned(t *testing.T) {
	db := setupAPIRateLimitDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.Setting{}))

	err := SaveAPIRateLimit(db, APIRateLimitUpdate{Requests: rateLimitIntPtr(10)}, "user:1")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidAPIRateLimit)
}

// A failed audit write rolls back the settings written in the same transaction, so no budget is saved unaudited.
func TestSaveAPIRateLimit_AuditFailureRollsBackSettings(t *testing.T) {
	db := setupAPIRateLimitDB(t)
	require.NoError(t, SaveAPIRateLimit(db, APIRateLimitUpdate{Burst: rateLimitIntPtr(30)}, "user:1"))
	require.NoError(t, db.Migrator().DropTable(&models.SecurityAudit{}))

	err := SaveAPIRateLimit(db, APIRateLimitUpdate{Requests: rateLimitIntPtr(10), Clear: []string{models.SecurityRateLimitBurstSettingKey}}, "user:1")

	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInvalidAPIRateLimit)
	assert.Equal(t, map[string]string{models.SecurityRateLimitBurstSettingKey: "30"}, settingValues(t, db))
}
