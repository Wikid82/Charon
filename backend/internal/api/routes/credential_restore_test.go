package routes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// restoreTestCipher returns a single-key cipher for the restore fix-up tests.
func restoreTestCipher(t *testing.T) crypto.VersionedCipher {
	t.Helper()
	key, err := crypto.GenerateNewKey()
	require.NoError(t, err)
	svc, err := crypto.NewEncryptionService(key)
	require.NoError(t, err)
	return cryptotest.SingleKey(svc)
}

// runCredentialFixups runs every credential restore fix-up in registration order, as a live restore does.
func runCredentialFixups(t *testing.T, db *gorm.DB, secrets crypto.VersionedCipher) {
	t.Helper()
	for _, fixup := range credentialRestoreFixups(secrets) {
		require.NoError(t, fixup.run(context.Background(), db), fixup.name)
	}
}

func TestCredentialRestoreFixups_RegisteredOrder(t *testing.T) {
	names := []string{}
	for _, fixup := range credentialRestoreFixups(nil) {
		names = append(names, fixup.name)
	}
	assert.Equal(t, []string{"stored_secrets", "console_enrollment_key"}, names)
}

// TestCredentialRestoreFixups_SealsKeylessBackupOnKeyedInstall covers a backup whose credentials were
// stored as entered, restored live onto an instance that now has a key. The fix-ups seal them and clear
// the enrollment copy in the same pass.
func TestCredentialRestoreFixups_SealsKeylessBackupOnKeyedInstall(t *testing.T) {
	db := newMigratedDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{ID: "gotify-restored", Name: "Gotify", Type: "gotify", URL: "https://gotify.example.test", LegacyToken: "gotify-restored-token", Enabled: true}).Error)
	require.NoError(t, db.Create(&models.WebPushSubscription{ID: "sub-restored", ProviderID: "gotify-restored", UserID: "u1", Endpoint: "https://push.example.test/restored", LegacyAuth: "restored-auth"}).Error)
	require.NoError(t, db.Create(&models.Setting{Key: services.SettingKeySMTPPassword, Value: "restored-smtp", Type: "string", Category: "smtp"}).Error)
	require.NoError(t, db.Create(&models.CrowdsecConsoleEnrollment{UUID: "enroll-restored", Status: "pending_acceptance", LegacyEnrollKey: "restored-copy"}).Error)
	cipher := restoreTestCipher(t)

	runCredentialFixups(t, db, cipher)

	var provider models.NotificationProvider
	require.NoError(t, db.First(&provider, "id = ?", "gotify-restored").Error)
	assert.Empty(t, provider.LegacyToken)
	assert.NotEmpty(t, provider.TokenEnc)

	var sub models.WebPushSubscription
	require.NoError(t, db.First(&sub, "id = ?", "sub-restored").Error)
	assert.Empty(t, sub.LegacyAuth)
	assert.NotEmpty(t, sub.AuthEnc)

	var smtp models.Setting
	require.NoError(t, db.First(&smtp, "key = ?", services.SettingKeySMTPPasswordEnc).Error)
	assert.NotEmpty(t, smtp.Value)

	var enrollment models.CrowdsecConsoleEnrollment
	require.NoError(t, db.First(&enrollment, "uuid = ?", "enroll-restored").Error)
	assert.Empty(t, enrollment.LegacyEnrollKey, "a restored enrollment copy is cleared")
}

// TestCredentialRestoreFixups_KeylessRestoreLeavesValuesAsEntered covers a restore onto an instance
// without a key: nothing is sealed and nothing is lost.
func TestCredentialRestoreFixups_KeylessRestoreLeavesValuesAsEntered(t *testing.T) {
	db := newMigratedDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{ID: "keyless", Name: "Gotify", Type: "gotify", URL: "https://gotify.example.test", LegacyToken: "as-entered", Enabled: true}).Error)

	runCredentialFixups(t, db, nil)

	var provider models.NotificationProvider
	require.NoError(t, db.First(&provider, "id = ?", "keyless").Error)
	assert.Equal(t, "as-entered", provider.LegacyToken)
	assert.Empty(t, provider.TokenEnc)
}

// TestAttachMailService_SharesOneInstance checks that the settings and user handlers receive the same
// mail service the notification service uses. The handlers are built here directly, because the
// registration function does not expose them.
func TestAttachMailService_SharesOneInstance(t *testing.T) {
	db := newMigratedDB(t)
	mail := services.NewMailService(db, services.WithMailSecretCipher(restoreTestCipher(t)))
	settings := handlers.NewSettingsHandler(db)
	users := handlers.NewUserHandler(db, nil)
	t.Cleanup(users.Close)

	attachMailService(mail, settings, users)

	assert.Same(t, mail, settings.MailService)
	assert.Same(t, mail, users.MailService)
}
