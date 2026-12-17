package services

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// openSealDB opens a file-backed database with the three tables the data fix reads.
func openSealDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "seal.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.WebPushSubscription{}, &models.Setting{}))
	return db
}

// seedLegacyCredentials stores one provider token, one subscriber auth and the SMTP password as entered.
func seedLegacyCredentials(t *testing.T, db *gorm.DB) (providerID, subscriptionID string) {
	t.Helper()
	provider := models.NotificationProvider{ID: "provider-seal", Name: "Gotify", Type: "gotify", URL: "https://gotify.example.test", LegacyToken: "gotify-token", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	sub := models.WebPushSubscription{ID: "sub-seal", ProviderID: provider.ID, UserID: "u1", Endpoint: "https://push.example.test/seal", LegacyAuth: "subscriber-auth"}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, db.Create(&models.Setting{Key: SettingKeySMTPPassword, Value: "smtp-secret", Type: "string", Category: "smtp"}).Error)
	return provider.ID, sub.ID
}

func TestSealStoredSecrets_MovesEveryLegacyValueUnderTheKey(t *testing.T) {
	logger.Init(true, io.Discard)
	db := openSealDB(t)
	providerID, subID := seedLegacyCredentials(t, db)
	cipher := storedSecretCipher(t)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, SealReport{ProviderTokens: 1, SubscriptionAuth: 1, MailCredentials: 1}, report)

	raw := readRawProviderSecret(t, db, providerID)
	assert.Empty(t, raw.Token)
	assert.NotEmpty(t, raw.TokenEnc)
	var provider models.NotificationProvider
	require.NoError(t, db.First(&provider, "id = ?", providerID).Error)
	opened, err := NewNotificationService(db, nil, WithSecretCipher(cipher)).openProviderToken(provider)
	require.NoError(t, err)
	assert.Equal(t, "gotify-token", opened)

	rawSub := readRawSubscriptionSecret(t, db, subID)
	assert.Empty(t, rawSub.LegacyAuth)
	assert.NotEmpty(t, rawSub.AuthEnc)

	_, legacyPresent := smtpSettingValue(t, db, SettingKeySMTPPassword)
	assert.False(t, legacyPresent)
	enc, encPresent := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	require.True(t, encPresent)
	plain, err := openValue(cipher, sealedValue{Cipher: enc})
	require.NoError(t, err)
	assert.Equal(t, "smtp-secret", plain)
}

func TestSealStoredSecrets_SecondRunChangesNothing(t *testing.T) {
	db := openSealDB(t)
	seedLegacyCredentials(t, db)
	cipher := storedSecretCipher(t)
	_, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	before := readRawProviderSecret(t, db, "provider-seal")

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, SealReport{}, report)
	assert.Equal(t, before, readRawProviderSecret(t, db, "provider-seal"))
}

func TestSealStoredSecrets_WithoutKeyKeepsValuesAndCountsThem(t *testing.T) {
	db := openSealDB(t)
	providerID, _ := seedLegacyCredentials(t, db)
	before := readRawProviderSecret(t, db, providerID)

	report, err := SealStoredSecrets(context.Background(), db, nil)
	require.NoError(t, err)
	assert.Equal(t, SealReport{KeptAsEntered: 3}, report)
	assert.Equal(t, before, readRawProviderSecret(t, db, providerID))
}

func TestSealStoredSecrets_TwoFormsWithReadableCipherKeepsCipherAndClearsLegacy(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	providerID, _ := seedLegacyCredentials(t, db)
	sealed, err := sealValue(cipher, "sealed-token")
	require.NoError(t, err)
	require.NoError(t, db.Exec("UPDATE notification_providers SET token_enc = ?, token_key_version = ? WHERE id = ?", sealed.Cipher, sealed.Version, providerID).Error)
	require.NoError(t, db.Exec("UPDATE notification_providers SET token = ? WHERE id = ?", "stale-legacy", providerID).Error)
	before := readRawProviderSecret(t, db, providerID)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, 0, report.ProviderTokens, "the encrypted form is kept, nothing is re-sealed")

	after := readRawProviderSecret(t, db, providerID)
	assert.Empty(t, after.Token)
	assert.Equal(t, before.TokenEnc, after.TokenEnc)
}

func TestSealStoredSecrets_TwoFormsWithUnreadableCipherSealsTheLegacyValue(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	providerID, _ := seedLegacyCredentials(t, db)
	otherKey, err := crypto.GenerateNewKey()
	require.NoError(t, err)
	foreign, err := crypto.NewEncryptionService(otherKey)
	require.NoError(t, err)
	unreadable, _, err := cryptotest.SingleKey(foreign).EncryptWithCurrentKey([]byte("lost"))
	require.NoError(t, err)
	require.NoError(t, db.Exec("UPDATE notification_providers SET token_enc = ? WHERE id = ?", unreadable, providerID).Error)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, 1, report.ProviderTokens, "the legacy value is the only readable copy and is sealed over the unreadable one")

	var provider models.NotificationProvider
	require.NoError(t, db.First(&provider, "id = ?", providerID).Error)
	opened, err := NewNotificationService(db, nil, WithSecretCipher(cipher)).openProviderToken(provider)
	require.NoError(t, err)
	assert.Equal(t, "gotify-token", opened)
}

func TestSealStoredSecrets_UnreadableCipherWithoutLegacyIsCounted(t *testing.T) {
	db := openSealDB(t)
	cipher := storedSecretCipher(t)
	providerID, _ := seedLegacyCredentials(t, db)
	require.NoError(t, db.Exec("UPDATE notification_providers SET token = '', token_enc = ? WHERE id = ?", "not-a-ciphertext", providerID).Error)

	report, err := SealStoredSecrets(context.Background(), db, cipher)
	require.NoError(t, err)
	assert.Equal(t, 1, report.Unreadable)
	raw := readRawProviderSecret(t, db, providerID)
	assert.Equal(t, "not-a-ciphertext", raw.TokenEnc, "an unreadable value is left as it is")
}

func TestSealStoredSecrets_LockedOrMissingTablesReturnAnError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "empty.db")), &gorm.Config{})
	require.NoError(t, err)

	_, err = SealStoredSecrets(context.Background(), db, storedSecretCipher(t))
	assert.Error(t, err, "the caller logs the failure and start-up continues")
}
