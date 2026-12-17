package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// smtpSettingValue returns the stored value of one settings row, or "" when the row is absent.
func smtpSettingValue(t *testing.T, db *gorm.DB, key string) (string, bool) {
	t.Helper()
	var row models.Setting
	result := db.Where("key = ?", key).Limit(1).Find(&row)
	require.NoError(t, result.Error)
	if result.RowsAffected == 0 {
		return "", false
	}
	return row.Value, true
}

func TestSaveSMTPConfig_WithKeyWritesEncryptedRowOnly(t *testing.T) {
	db := setupMailTestDB(t)
	cipher := storedSecretCipher(t)
	svc := NewMailService(db, WithMailSecretCipher(cipher))

	require.NoError(t, svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"}))

	_, legacyPresent := smtpSettingValue(t, db, SettingKeySMTPPassword)
	assert.False(t, legacyPresent, "the value as entered is not kept beside the encrypted one")
	enc, present := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	require.True(t, present)
	assert.NotEmpty(t, enc)
	assert.NotContains(t, enc, "smtp-secret")

	config, err := svc.GetSMTPConfig()
	require.NoError(t, err)
	assert.Equal(t, "smtp-secret", config.Password)
}

func TestSaveSMTPConfig_WithoutKeyWritesLegacyRowOnly(t *testing.T) {
	db := setupMailTestDB(t)
	svc := NewMailService(db)

	require.NoError(t, svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"}))

	legacy, present := smtpSettingValue(t, db, SettingKeySMTPPassword)
	require.True(t, present)
	assert.Equal(t, "smtp-secret", legacy)
	_, encPresent := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	assert.False(t, encPresent)
}

func TestSaveSMTPConfig_WithKeyMovesLegacyRowIntoEncryptedRow(t *testing.T) {
	db := setupMailTestDB(t)
	require.NoError(t, NewMailService(db).SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"}))

	svc := NewMailService(db, WithMailSecretCipher(storedSecretCipher(t)))
	config, err := svc.GetSMTPConfig()
	require.NoError(t, err)
	require.Equal(t, "smtp-secret", config.Password)
	require.NoError(t, svc.SaveSMTPConfig(config))

	_, legacyPresent := smtpSettingValue(t, db, SettingKeySMTPPassword)
	assert.False(t, legacyPresent)
	_, encPresent := smtpSettingValue(t, db, SettingKeySMTPPasswordEnc)
	assert.True(t, encPresent)
	reread, err := svc.GetSMTPConfig()
	require.NoError(t, err)
	assert.Equal(t, "smtp-secret", reread.Password)
}

func TestGetSMTPConfig_EncryptedPasswordWithoutKeyReportsMissingKey(t *testing.T) {
	db := setupMailTestDB(t)
	require.NoError(t, NewMailService(db, WithMailSecretCipher(storedSecretCipher(t))).
		SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587, Password: "smtp-secret"}))

	_, err := NewMailService(db).GetSMTPConfig()
	assert.ErrorIs(t, err, ErrEncryptionKeyMissing)
}

func TestGetSMTPConfig_EmptyPasswordWithKeyStaysEmpty(t *testing.T) {
	db := setupMailTestDB(t)
	svc := NewMailService(db, WithMailSecretCipher(storedSecretCipher(t)))
	require.NoError(t, svc.SaveSMTPConfig(&SMTPConfig{Host: "smtp.example.test", Port: 587}))

	config, err := svc.GetSMTPConfig()
	require.NoError(t, err)
	assert.Empty(t, config.Password)
}
