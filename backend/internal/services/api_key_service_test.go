package services

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
)

// apiKeyTestClock is a settable clock for the API key service tests.
type apiKeyTestClock struct{ now time.Time }

func (c *apiKeyTestClock) Now() time.Time { return c.now }

func (c *apiKeyTestClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newAPIKeyTestService(t *testing.T) (*APIKeyService, *apiKeyTestClock, *gorm.DB) {
	t.Helper()
	db := openInviteTestDB(t)
	clock := &apiKeyTestClock{now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	return NewAPIKeyService(db, clock.Now), clock, db
}

func seedAPIKeyUser(t *testing.T, db *gorm.DB, email string, role models.UserRole) *models.User {
	t.Helper()
	user := models.User{UUID: uuid.NewString(), Email: email, Name: email, Role: role, Enabled: true}
	require.NoError(t, db.Create(&user).Error)
	return &user
}

func reloadAPIKeyUser(t *testing.T, db *gorm.DB, id uint) models.User {
	t.Helper()
	var user models.User
	require.NoError(t, db.First(&user, id).Error)
	return user
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestAPIKeyService_GenerateStoresOnlyTheHash(t *testing.T) {
	svc, clock, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-hash@example.com", models.RoleUser)

	plaintext, prefix, created, err := svc.Generate(user.ID)
	require.NoError(t, err)

	assert.True(t, LooksLikeAPIKey(plaintext))
	assert.Equal(t, plaintext[:12], prefix)
	assert.WithinDuration(t, clock.now, created, time.Second)

	stored := reloadAPIKeyUser(t, db, user.ID)
	require.NotNil(t, stored.APIKeyHash)
	assert.Equal(t, sha256Hex(plaintext), *stored.APIKeyHash)
	assert.Equal(t, prefix, stored.APIKeyPrefix)
	require.NotNil(t, stored.APIKeyCreatedAt)
	assert.WithinDuration(t, created, *stored.APIKeyCreatedAt, time.Second)
	assert.Nil(t, stored.APIKeyLastUsedAt)
	assert.Nil(t, stored.LegacyAPIKey)
}

func TestAPIKeyService_GeneratedPlaintextNeverReachesAnyColumn(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-no-plaintext@example.com", models.RoleUser)

	plaintext, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)

	var rows []map[string]any
	require.NoError(t, db.Table("users").Find(&rows).Error)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		for column, value := range row {
			if s, ok := value.(string); ok {
				assert.NotContains(t, s, plaintext, "column %s holds the plaintext key", column)
			}
		}
	}
}

func TestAPIKeyService_GenerateReplacesThePreviousKey(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-regen@example.com", models.RoleUser)

	oldKey, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)
	newKey, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)
	require.NotEqual(t, oldKey, newKey)

	_, err = svc.Authenticate(oldKey)
	assert.ErrorIs(t, err, ErrAPIKeyInvalid)

	found, err := svc.Authenticate(newKey)
	require.NoError(t, err)
	assert.Equal(t, user.ID, found.ID)
}

func TestAPIKeyService_GenerateUnknownUserFails(t *testing.T) {
	svc, _, _ := newAPIKeyTestService(t)

	_, _, _, err := svc.Generate(999999)
	require.Error(t, err)
}

func TestAPIKeyService_AuthenticateReturnsUserWithRole(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-auth@example.com", models.RoleAdmin)
	plaintext, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)

	found, err := svc.Authenticate(plaintext)
	require.NoError(t, err)
	assert.Equal(t, user.ID, found.ID)
	assert.Equal(t, models.RoleAdmin, found.Role)
}

func TestAPIKeyService_AuthenticateRejectsUnknownAndMalformedKeys(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-reject@example.com", models.RoleUser)
	_, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)

	wellFormedButUnknown := APIKeyPrefix + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for name, raw := range map[string]string{
		"empty":          "",
		"no prefix":      strings.Repeat("a", 43),
		"wrong length":   APIKeyPrefix + "short",
		"unknown key":    wellFormedButUnknown,
		"jwt-shaped":     "eyJhbGciOiJIUzI1NiJ9.e30.sig",
		"prefix only":    APIKeyPrefix,
		"wrong trailing": APIKeyPrefix + strings.Repeat("!", 43),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.Authenticate(raw)
			assert.ErrorIs(t, err, ErrAPIKeyInvalid)
		})
	}
}

func TestAPIKeyService_AuthenticateRejectsDisabledAndLockedUsers(t *testing.T) {
	svc, clock, db := newAPIKeyTestService(t)

	disabled := seedAPIKeyUser(t, db, "keys-disabled@example.com", models.RoleUser)
	disabledKey, _, _, err := svc.Generate(disabled.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.User{}).Where("id = ?", disabled.ID).Update("enabled", false).Error)

	locked := seedAPIKeyUser(t, db, "keys-locked@example.com", models.RoleUser)
	lockedKey, _, _, err := svc.Generate(locked.ID)
	require.NoError(t, err)
	until := clock.now.Add(time.Minute)
	require.NoError(t, db.Model(&models.User{}).Where("id = ?", locked.ID).Update("locked_until", until).Error)

	_, err = svc.Authenticate(disabledKey)
	assert.ErrorIs(t, err, ErrAPIKeyInvalid)

	_, err = svc.Authenticate(lockedKey)
	assert.ErrorIs(t, err, ErrAPIKeyInvalid)

	// Once the lock has passed the key works again.
	clock.Advance(2 * time.Minute)
	found, err := svc.Authenticate(lockedKey)
	require.NoError(t, err)
	assert.Equal(t, locked.ID, found.ID)
}

func TestAPIKeyService_AuthenticateThrottlesLastUsedUpdates(t *testing.T) {
	svc, clock, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-throttle@example.com", models.RoleUser)
	plaintext, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)

	_, err = svc.Authenticate(plaintext)
	require.NoError(t, err)
	first := reloadAPIKeyUser(t, db, user.ID).APIKeyLastUsedAt
	require.NotNil(t, first)
	assert.WithinDuration(t, clock.now, *first, time.Second)

	// A second use inside the same minute leaves the stored time alone.
	clock.Advance(30 * time.Second)
	_, err = svc.Authenticate(plaintext)
	require.NoError(t, err)
	assert.Equal(t, *first, *reloadAPIKeyUser(t, db, user.ID).APIKeyLastUsedAt)

	// After a minute the stored time moves forward.
	clock.Advance(31 * time.Second)
	_, err = svc.Authenticate(plaintext)
	require.NoError(t, err)
	assert.WithinDuration(t, clock.now, *reloadAPIKeyUser(t, db, user.ID).APIKeyLastUsedAt, time.Second)
}

func TestAPIKeyService_AuthenticateSurfacesLookupFailure(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	plaintext, _, _, err := svc.Generate(seedAPIKeyUser(t, db, "keys-lookup-fail@example.com", models.RoleUser).ID)
	require.NoError(t, err)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	_, err = svc.Authenticate(plaintext)
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrAPIKeyInvalid))
}

func TestAPIKeyService_RevokeInvalidatesAndIsIdempotent(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	user := seedAPIKeyUser(t, db, "keys-revoke@example.com", models.RoleUser)
	plaintext, _, _, err := svc.Generate(user.ID)
	require.NoError(t, err)

	require.NoError(t, svc.Revoke(user.ID))
	require.NoError(t, svc.Revoke(user.ID))

	stored := reloadAPIKeyUser(t, db, user.ID)
	assert.Nil(t, stored.APIKeyHash)
	assert.Empty(t, stored.APIKeyPrefix)
	assert.Nil(t, stored.APIKeyCreatedAt)
	assert.Nil(t, stored.APIKeyLastUsedAt)

	_, err = svc.Authenticate(plaintext)
	assert.ErrorIs(t, err, ErrAPIKeyInvalid)
}

func TestAPIKeyService_GenerateStorageFailureIsReported(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	plaintext, _, _, err := svc.Generate(1)
	require.Error(t, err)
	assert.Empty(t, plaintext, "a key that was not stored is never handed out")
}

func TestAPIKeyService_LastUsedWriteFailureDoesNotRefuseTheKey(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	hook := logtest.NewLocal(logger.Log().Logger)
	t.Cleanup(func() { hook.Reset() })
	plaintext, _, _, err := svc.Generate(seedAPIKeyUser(t, db, "keys-last-used-fail@example.com", models.RoleUser).ID)
	require.NoError(t, err)
	writeFailure := errors.New("injected last-used write failure")
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_update", func(tx *gorm.DB) {
		_ = tx.AddError(writeFailure)
	}))

	user, err := svc.Authenticate(plaintext)
	require.NoError(t, err)
	require.NotNil(t, user)

	var warned bool
	for _, entry := range hook.AllEntries() {
		if entry.Level == logrus.WarnLevel {
			warned = true
			assert.NotContains(t, entry.Message+fmt.Sprint(entry.Data), plaintext, "the log must not hold the key")
			assert.NotContains(t, fmt.Sprint(entry.Data), sha256Hex(plaintext), "the log must not hold the hash")
		}
	}
	assert.True(t, warned, "the failed write must be logged")
}

func TestAPIKeyService_RevokeFailureIsReported(t *testing.T) {
	svc, _, db := newAPIKeyTestService(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	require.Error(t, svc.Revoke(1))
}

func TestLooksLikeAPIKey(t *testing.T) {
	valid := APIKeyPrefix + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	assert.True(t, LooksLikeAPIKey(valid))

	for name, token := range map[string]string{
		"empty":            "",
		"no prefix":        strings.TrimPrefix(valid, APIKeyPrefix),
		"short body":       valid[:len(valid)-1],
		"long body":        valid + "A",
		"standard base64":  APIKeyPrefix + strings.Repeat("+", 43),
		"invalid alphabet": APIKeyPrefix + strings.Repeat("%", 43),
	} {
		t.Run(name, func(t *testing.T) {
			assert.False(t, LooksLikeAPIKey(token))
		})
	}
}
