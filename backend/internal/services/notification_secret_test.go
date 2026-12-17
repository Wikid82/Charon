package services

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// rawProviderSecret reads the credential columns exactly as they are stored.
type rawProviderSecret struct {
	Token           string
	TokenEnc        string
	TokenKeyVersion int
}

func readRawProviderSecret(t *testing.T, db *gorm.DB, id string) rawProviderSecret {
	t.Helper()
	var raw rawProviderSecret
	require.NoError(t, db.Raw("SELECT token, token_enc, token_key_version FROM notification_providers WHERE id = ?", id).Scan(&raw).Error)
	return raw
}

// rawSubscriptionSecret reads the Web Push auth columns exactly as they are stored.
type rawSubscriptionSecret struct {
	LegacyAuth             string
	AuthEnc                string
	SubscriptionKeyVersion int
}

func readRawSubscriptionSecret(t *testing.T, db *gorm.DB, id string) rawSubscriptionSecret {
	t.Helper()
	var raw rawSubscriptionSecret
	require.NoError(t, db.Raw("SELECT auth, auth_enc, auth_key_version FROM web_push_subscriptions WHERE id = ?", id).Scan(&raw).Error)
	return raw
}

func gotifyProvider(token string) models.NotificationProvider {
	return models.NotificationProvider{
		Name:     "Gotify",
		Type:     "gotify",
		URL:      "https://gotify.example.test",
		Token:    token,
		Template: "minimal",
		Enabled:  true,
	}
}

func TestCreateProvider_WithKeyStoresOnlyTheCiphertext(t *testing.T) {
	db := setupNotificationTestDB(t)
	cipher := storedSecretCipher(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(cipher))

	provider := gotifyProvider("gotify-token")
	require.NoError(t, svc.CreateProvider(&provider))

	raw := readRawProviderSecret(t, db, provider.ID)
	assert.Empty(t, raw.Token)
	assert.NotEmpty(t, raw.TokenEnc)
	assert.NotContains(t, raw.TokenEnc, "gotify-token")

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	assert.True(t, stored.HasStoredToken())
	opened, err := svc.openProviderToken(stored)
	require.NoError(t, err)
	assert.Equal(t, "gotify-token", opened)
}

func TestCreateProvider_WithoutKeyKeepsTokenAsEntered(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)

	provider := gotifyProvider("gotify-token")
	require.NoError(t, svc.CreateProvider(&provider))

	raw := readRawProviderSecret(t, db, provider.ID)
	assert.Equal(t, "gotify-token", raw.Token)
	assert.Empty(t, raw.TokenEnc)

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	opened, err := svc.openProviderToken(stored)
	require.NoError(t, err)
	assert.Equal(t, "gotify-token", opened)
}

func TestCreateProvider_NonTokenTypeStoresNoCredential(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))

	provider := models.NotificationProvider{Name: "Discord", Type: "discord", URL: "https://discord.com/api/webhooks/1/x", Template: "minimal", Enabled: true, Token: "ignored"}
	require.NoError(t, svc.CreateProvider(&provider))

	raw := readRawProviderSecret(t, db, provider.ID)
	assert.Empty(t, raw.Token)
	assert.Empty(t, raw.TokenEnc)
}

func TestUpdateProvider_WithoutTokenLeavesStoredCiphertextAlone(t *testing.T) {
	db := setupNotificationTestDB(t)
	cipher := storedSecretCipher(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(cipher))

	provider := gotifyProvider("gotify-token")
	require.NoError(t, svc.CreateProvider(&provider))
	before := readRawProviderSecret(t, db, provider.ID)

	update := gotifyProvider("")
	update.ID = provider.ID
	update.Name = "Renamed"
	require.NoError(t, svc.UpdateProvider(&update))

	assert.Equal(t, before, readRawProviderSecret(t, db, provider.ID), "a rename must not rewrite the credential columns")
	assert.True(t, update.HasStoredToken(), "the answer reflects the stored credential")
}

func TestUpdateProvider_WithTokenReplacesTheCiphertext(t *testing.T) {
	db := setupNotificationTestDB(t)
	cipher := storedSecretCipher(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(cipher))

	provider := gotifyProvider("old-token")
	require.NoError(t, svc.CreateProvider(&provider))
	before := readRawProviderSecret(t, db, provider.ID)

	update := gotifyProvider("new-token")
	update.ID = provider.ID
	require.NoError(t, svc.UpdateProvider(&update))

	after := readRawProviderSecret(t, db, provider.ID)
	assert.NotEqual(t, before.TokenEnc, after.TokenEnc)
	assert.Empty(t, after.Token)

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	opened, err := svc.openProviderToken(stored)
	require.NoError(t, err)
	assert.Equal(t, "new-token", opened)
}

func TestUpdateProvider_NonTokenTypeClearsStoredCredential(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	provider := gotifyProvider("legacy-token")
	require.NoError(t, svc.CreateProvider(&provider))
	require.NotEmpty(t, readRawProviderSecret(t, db, provider.ID).Token)

	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("id = ?", provider.ID).Update("type", "discord").Error)
	update := models.NotificationProvider{ID: provider.ID, Name: "Discord", URL: "https://discord.com/api/webhooks/1/x", Template: "minimal", Enabled: true}
	require.NoError(t, svc.UpdateProvider(&update))

	raw := readRawProviderSecret(t, db, provider.ID)
	assert.Empty(t, raw.Token)
	assert.Empty(t, raw.TokenEnc)
}

func TestOpenProviderToken_UnreadableWithoutKeyIsNamed(t *testing.T) {
	db := setupNotificationTestDB(t)
	sealing := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))
	provider := gotifyProvider("gotify-token")
	require.NoError(t, sealing.CreateProvider(&provider))

	keyless := NewNotificationService(db, nil)
	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)

	_, err := keyless.openProviderToken(stored)
	assert.ErrorIs(t, err, ErrEncryptionKeyMissing)

	_, err = keyless.providerWithCredential(stored)
	assert.ErrorIs(t, err, ErrProviderCredentialUnreadable)
}

func TestTestProvider_UnreadableCredentialAnswersWithNamedError(t *testing.T) {
	db := setupNotificationTestDB(t)
	sealing := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))
	provider := gotifyProvider("gotify-token")
	require.NoError(t, sealing.CreateProvider(&provider))
	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)

	keyless := NewNotificationService(db, nil)
	err := keyless.TestProvider(stored)
	assert.ErrorIs(t, err, ErrProviderCredentialUnreadable)
}

func TestNotificationProvider_UnsealedTokenFailsClosed(t *testing.T) {
	db := setupNotificationTestDB(t)
	err := db.Create(&models.NotificationProvider{ID: "raw", Name: "Raw", Type: "gotify", Token: "never-sealed"}).Error
	require.Error(t, err)
	assert.True(t, errors.Is(err, models.ErrSecretNotSealed))
}

func TestRegisterWebPushSubscription_WithKeyStoresOnlyTheCiphertext(t *testing.T) {
	db := setupWebPushServiceTestDB(t)
	cipher := storedSecretCipher(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(cipher))
	_, err := svc.ProvisionWebPush("Browser Push", "mailto:ops@example.com")
	require.NoError(t, err)

	p256dh, auth := validSubscriberKeys(t)
	sub, created, err := svc.RegisterWebPushSubscription("user-1", WebPushSubscribeInput{
		Endpoint: "https://push.example.test/sub-1", P256dh: p256dh, Auth: auth,
	})
	require.NoError(t, err)
	require.True(t, created)

	raw := readRawSubscriptionSecret(t, db, sub.ID)
	assert.Empty(t, raw.LegacyAuth)
	assert.NotEmpty(t, raw.AuthEnc)
	assert.NotContains(t, raw.AuthEnc, auth)

	var stored models.WebPushSubscription
	require.NoError(t, db.First(&stored, "id = ?", sub.ID).Error)
	opened, err := svc.openSubscriptionAuth(stored)
	require.NoError(t, err)
	assert.Equal(t, auth, opened)

	// Re-registration writes fresh ciphertext and the same subscriber auth still opens.
	_, created, err = svc.RegisterWebPushSubscription("user-1", WebPushSubscribeInput{
		Endpoint: "https://push.example.test/sub-1", P256dh: p256dh, Auth: auth,
	})
	require.NoError(t, err)
	assert.False(t, created)
}

func TestDispatchWebPush_UnreadableSubscriptionIsSkippedWithoutPruning(t *testing.T) {
	logger.Init(true, io.Discard)
	db := setupWebPushAdapterTestDB(t)
	sealing := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))
	provider := validWebPushProvider(t)
	provider.Token, provider.LegacyToken = provider.LegacyToken, "" // the service seals the key it is given
	require.NoError(t, sealing.CreateProvider(&provider))
	p256dh, auth := validSubscriberKeys(t)
	sub := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u1", Endpoint: "https://push.example.net/c", P256dh: p256dh}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, sealing.sealSubscriptionAuth(&sub, auth))
	require.NoError(t, db.Save(&sub).Error)

	rt := newStatusByEndpointRoundTripper()
	keyless := NewNotificationService(db, nil, WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))
	var stored models.WebPushSubscription
	require.NoError(t, db.First(&stored, "id = ?", sub.ID).Error)
	var storedProvider models.NotificationProvider
	require.NoError(t, db.First(&storedProvider, "id = ?", provider.ID).Error)

	keyless.dispatchWebPushViaNotify(context.Background(), storedProvider, "test", "Title", "Message", nil)

	assert.Equal(t, 0, rt.count("https://push.example.net/c"), "an unreadable subscription is not sent to")
	var after models.WebPushSubscription
	require.NoError(t, db.First(&after, "id = ?", sub.ID).Error)
	assert.Equal(t, 0, after.FailureCount, "a missing key must not count as a delivery failure")
}

func TestDispatchWebPush_SealedVAPIDKeyStillSends(t *testing.T) {
	db := setupWebPushAdapterTestDB(t)
	cipher := storedSecretCipher(t)
	sealing := NewNotificationService(db, nil, WithSecretCipher(cipher))
	provider := validWebPushProvider(t)
	provider.Token, provider.LegacyToken = provider.LegacyToken, "" // the service seals the key it is given
	require.NoError(t, sealing.CreateProvider(&provider))
	p256dh, auth := validSubscriberKeys(t)
	sub := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u1", Endpoint: "https://push.example.net/d", P256dh: p256dh}
	require.NoError(t, db.Create(&sub).Error)
	require.NoError(t, sealing.sealSubscriptionAuth(&sub, auth))
	require.NoError(t, db.Save(&sub).Error)

	rt := newStatusByEndpointRoundTripper()
	svc := NewNotificationService(db, nil, WithSecretCipher(cipher), WithNotifyTransportWrapper(newWebPushTestWrapper(rt)))
	var storedProvider models.NotificationProvider
	require.NoError(t, db.First(&storedProvider, "id = ?", provider.ID).Error)

	svc.dispatchWebPushViaNotify(context.Background(), storedProvider, "test", "Title", "Message", nil)
	assert.Equal(t, 1, rt.count("https://push.example.net/d"))
}
