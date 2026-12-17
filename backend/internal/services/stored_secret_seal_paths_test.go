package services

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/models"
)

// otherKeyCiphertext returns a ciphertext written under a key the test cipher does not hold.
func otherKeyCiphertext(t *testing.T) string {
	t.Helper()
	key, err := crypto.GenerateNewKey()
	require.NoError(t, err)
	svc, err := crypto.NewEncryptionService(key)
	require.NoError(t, err)
	out, _, err := cryptotest.SingleKey(svc).EncryptWithCurrentKey([]byte("other"))
	require.NoError(t, err)
	return out
}

// sealDBWithTables opens a file-backed database holding only the given tables.
func sealDBWithTables(t *testing.T, tables ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "partial.db")), &gorm.Config{})
	require.NoError(t, err)
	if len(tables) > 0 {
		require.NoError(t, db.AutoMigrate(tables...))
	}
	return db
}

// rejectWrites makes every statement of the given kind on table fail.
func rejectWrites(t *testing.T, db *gorm.DB, table, event string) {
	t.Helper()
	require.NoError(t, db.Exec("CREATE TRIGGER reject_"+event+"_"+table+" BEFORE "+event+" ON "+table+
		" BEGIN SELECT RAISE(ABORT, 'write rejected'); END").Error)
}

func TestSealStoredSecrets_TwoFormsForSubscriptionAndMailKeepTheEncryptedForm(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	_, subID := seedLegacyCredentials(t, db)
	require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)

	sealedAuth, err := sealValue(cipher, "sealed-auth")
	require.NoError(t, err)
	require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth_enc = ?, auth_key_version = ? WHERE id = ?", sealedAuth.Cipher, sealedAuth.Version, subID).Error)
	sealedPassword, err := sealValue(cipher, "sealed-password")
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.Setting{Key: SettingKeySMTPPasswordEnc, Value: sealedPassword.Cipher, Type: "string", Category: "smtp"}).Error)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, SealReport{}, report)

	raw := readRawSubscriptionSecret(t, db, subID)
	assert.Empty(t, raw.LegacyAuth)
	assert.Equal(t, sealedAuth.Cipher, raw.AuthEnc)
	_, legacyPresent := smtpSettingValue(t, db, SettingKeySMTPPassword)
	assert.False(t, legacyPresent)
	enc, _ := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	assert.Equal(t, sealedPassword.Cipher, enc)
}

func TestSealStoredSecrets_SubscriptionWithUnreadableCipherSealsTheValueAsEntered(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	_, subID := seedLegacyCredentials(t, db)
	require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth_enc = ? WHERE id = ?", otherKeyCiphertext(t), subID).Error)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, 1, report.SubscriptionAuth)

	var sub models.WebPushSubscription
	require.NoError(t, db.First(&sub, "id = ?", subID).Error)
	opened, err := NewNotificationService(db, nil, WithSecretCipher(cipher)).openSubscriptionAuth(sub)
	require.NoError(t, err)
	assert.Equal(t, "subscriber-auth", opened)
}

func TestSealStoredSecrets_UnreadableSubscriptionAndMailWithoutValueAsEnteredAreCounted(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	_, subID := seedLegacyCredentials(t, db)
	require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth = '', auth_enc = ? WHERE id = ?", "not-a-ciphertext", subID).Error)
	require.NoError(t, db.Where("key = ?", SettingKeySMTPPassword).Delete(&models.Setting{}).Error)
	require.NoError(t, db.Create(&models.Setting{Key: SettingKeySMTPPasswordEnc, Value: "not-a-ciphertext", Type: "string", Category: "smtp"}).Error)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, 2, report.Unreadable)
	assert.Equal(t, 1, report.ProviderTokens)
	assert.Equal(t, "not-a-ciphertext", readRawSubscriptionSecret(t, db, subID).AuthEnc)
}

func TestSealStoredSecrets_MissingTableIsReported(t *testing.T) {
	cases := []struct {
		name   string
		tables []any
		cipher bool
	}{
		{name: "subscriptions with key", tables: []any{&models.NotificationProvider{}}, cipher: true},
		{name: "settings with key", tables: []any{&models.NotificationProvider{}, &models.WebPushSubscription{}}, cipher: true},
		{name: "subscriptions without key", tables: []any{&models.NotificationProvider{}}},
		{name: "settings without key", tables: []any{&models.NotificationProvider{}, &models.WebPushSubscription{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := sealDBWithTables(t, tc.tables...)
			var cipher crypto.VersionedCipher
			if tc.cipher {
				cipher = storedSecretCipher(t)
			}
			_, err := SealStoredSecrets(context.Background(), db, cipher)
			assert.Error(t, err)
		})
	}
}

func TestSealStoredSecrets_ProviderLoadOrCountFailureIsReported(t *testing.T) {
	for _, withKey := range []bool{true, false} {
		db := openSealDB(t)
		// A column the data fix reads is missing, so the provider query fails after the lock is taken.
		require.NoError(t, db.Exec("ALTER TABLE notification_providers DROP COLUMN token").Error)
		var cipher crypto.VersionedCipher
		if withKey {
			cipher = storedSecretCipher(t)
		}
		_, err := SealStoredSecrets(context.Background(), db, cipher)
		assert.Error(t, err)
	}
}

func TestSealStoredSecrets_SealFailureIsReported(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, db *gorm.DB)
	}{
		{name: "provider token", prepare: func(t *testing.T, db *gorm.DB) {}},
		{name: "subscription auth", prepare: func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
		}},
		{name: "mail password", prepare: func(t *testing.T, db *gorm.DB) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth = ''").Error)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openSealDB(t)
			seedLegacyCredentials(t, db)
			tc.prepare(t, db)
			_, err := SealStoredSecrets(context.Background(), db, failingCipher{})
			assert.Error(t, err)
		})
	}
}

func TestSealStoredSecrets_WriteFailureIsReported(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, db *gorm.DB, cipher crypto.VersionedCipher)
	}{
		{name: "provider token moved", prepare: func(t *testing.T, db *gorm.DB, _ crypto.VersionedCipher) {
			rejectWrites(t, db, "notification_providers", "UPDATE")
		}},
		{name: "provider value as entered cleared", prepare: func(t *testing.T, db *gorm.DB, cipher crypto.VersionedCipher) {
			sealed, err := sealValue(cipher, "sealed-token")
			require.NoError(t, err)
			require.NoError(t, db.Exec("UPDATE notification_providers SET token_enc = ?, token_key_version = ?", sealed.Cipher, sealed.Version).Error)
			rejectWrites(t, db, "notification_providers", "UPDATE")
		}},
		{name: "subscription auth moved", prepare: func(t *testing.T, db *gorm.DB, _ crypto.VersionedCipher) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			rejectWrites(t, db, "web_push_subscriptions", "UPDATE")
		}},
		{name: "subscription value as entered cleared", prepare: func(t *testing.T, db *gorm.DB, cipher crypto.VersionedCipher) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			sealed, err := sealValue(cipher, "sealed-auth")
			require.NoError(t, err)
			require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth_enc = ?, auth_key_version = ?", sealed.Cipher, sealed.Version).Error)
			rejectWrites(t, db, "web_push_subscriptions", "UPDATE")
		}},
		{name: "mail password written", prepare: func(t *testing.T, db *gorm.DB, _ crypto.VersionedCipher) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth = ''").Error)
			rejectWrites(t, db, "settings", "INSERT")
		}},
		{name: "mail password as entered removed", prepare: func(t *testing.T, db *gorm.DB, _ crypto.VersionedCipher) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth = ''").Error)
			rejectWrites(t, db, "settings", "DELETE")
		}},
		{name: "mail password two forms", prepare: func(t *testing.T, db *gorm.DB, cipher crypto.VersionedCipher) {
			require.NoError(t, db.Exec("UPDATE notification_providers SET token = ''").Error)
			require.NoError(t, db.Exec("UPDATE web_push_subscriptions SET auth = ''").Error)
			sealed, err := sealValue(cipher, "sealed-password")
			require.NoError(t, err)
			require.NoError(t, db.Create(&models.Setting{Key: SettingKeySMTPPasswordEnc, Value: sealed.Cipher, Type: "string", Category: "smtp"}).Error)
			rejectWrites(t, db, "settings", "DELETE")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openSealDB(t)
			cipher := storedSecretCipher(t)
			seedLegacyCredentials(t, db)
			tc.prepare(t, db, cipher)
			_, err := SealStoredSecrets(context.Background(), db, cipher)
			assert.Error(t, err)
		})
	}
}

func TestPlanSeal_NothingStoredMeansNothingToDo(t *testing.T) {
	assert.Equal(t, sealNothing, planSeal(storedSecretCipher(t), "", 0, ""))
}
