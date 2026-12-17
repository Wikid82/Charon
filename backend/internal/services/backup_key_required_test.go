package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestComputeEncryptionKeyRequired_ClearedPassphraseDoesNotRequireKey checks that a
// backup passphrase setting cleared to an empty value no longer makes the restore
// warning ask for the encryption key, while a stored passphrase still does.
func TestComputeEncryptionKeyRequired_ClearedPassphraseDoesNotRequireKey(t *testing.T) {
	db := newSecretWriteDB(t)
	require.NoError(t, db.Exec("CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT)").Error)
	const key = "backup.encryption_passphrase_enc"
	svc := &BackupService{db: db}

	require.NoError(t, db.Exec("INSERT INTO settings (key, value) VALUES (?, ?)", key, "").Error)
	assert.False(t, svc.computeEncryptionKeyRequired(), "a cleared passphrase needs no key")

	require.NoError(t, db.Exec("UPDATE settings SET value = ? WHERE key = ?", "ciphertext", key).Error)
	assert.True(t, svc.computeEncryptionKeyRequired(), "a stored passphrase needs the key")
}

// TestComputeEncryptionKeyRequired_DiscordProviderWithoutTokenDoesNotRequireKey checks that
// a notification provider row without a credential does not make a backup need the key,
// while a provider row that holds a sealed credential does.
func TestComputeEncryptionKeyRequired_DiscordProviderWithoutTokenDoesNotRequireKey(t *testing.T) {
	db := newSecretWriteDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.WebPushSubscription{}))
	svc := &BackupService{db: db}

	require.NoError(t, db.Create(&models.NotificationProvider{ID: "discord-1", Name: "Discord", Type: "discord", URL: "https://discord.com/api/webhooks/1/x", Enabled: true}).Error)
	assert.False(t, svc.computeEncryptionKeyRequired(), "a provider without a credential needs no key")

	require.NoError(t, db.Exec("UPDATE notification_providers SET token_enc = ?, token_key_version = ? WHERE id = ?", "ciphertext", 1, "discord-1").Error)
	assert.True(t, svc.computeEncryptionKeyRequired(), "a sealed credential needs the key")
}
