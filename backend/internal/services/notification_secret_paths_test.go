package services

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func TestCreateProvider_SealFailureIsReported(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(failingCipher{}))

	provider := gotifyProvider("gotify-token")
	require.Error(t, svc.CreateProvider(&provider))

	var count int64
	require.NoError(t, db.Model(&models.NotificationProvider{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestUpdateProvider_SealFailureLeavesStoredTokenAlone(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := gotifyProvider("old-token")
	require.NoError(t, NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t))).CreateProvider(&provider))
	before := readRawProviderSecret(t, db, provider.ID)

	update := gotifyProvider("new-token")
	update.ID = provider.ID
	require.Error(t, NewNotificationService(db, nil, WithSecretCipher(failingCipher{})).UpdateProvider(&update))
	assert.Equal(t, before, readRawProviderSecret(t, db, provider.ID))
}

func TestUpdateProvider_SlackWithUnreadableStoredURLValidatesTheNewOne(t *testing.T) {
	db := setupNotificationTestDB(t)
	// #nosec G101 -- test fixture with a non-functional webhook URL
	provider := models.NotificationProvider{Name: "Slack", Type: "slack", URL: "#alerts", Token: "https://hooks.slack.com/services/T000/B000/XXXX", Template: "minimal", Enabled: true}
	require.NoError(t, NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t))).CreateProvider(&provider))

	update := provider
	update.Token = "https://hooks.slack.com/services/T000/B000/YYYY"
	err := NewNotificationService(db, nil, WithSecretCipher(failingCipher{})).UpdateProvider(&update)
	assert.Error(t, err, "the new value cannot be sealed with a cipher that fails")
}

func TestDispatchViaNotify_UnreadableTokenSkipsTheProvider(t *testing.T) {
	db := setupNotificationTestDB(t)
	provider := gotifyProvider("gotify-token")
	require.NoError(t, NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t))).CreateProvider(&provider))
	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)

	svc := NewNotificationService(db, nil, WithSecretCipher(failingCipher{}))
	assert.NotPanics(t, func() {
		svc.dispatchViaNotify(context.Background(), stored, "test", "Title", "Message", map[string]any{})
	})
}

func TestRegisterWebPushSubscription_SealFailureIsReported(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.WebPushSubscription{}))
	provider := models.NotificationProvider{Name: "Push", Type: "webpush", LegacyToken: "vapid-private", ServiceConfig: `{"vapid_public_key":"pub","vapid_subject":"mailto:a@example.test"}`, Template: "minimal", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	input := WebPushSubscribeInput{Endpoint: "https://push.example.test/sub", P256dh: "p256dh-key", Auth: "subscriber-auth"}

	_, _, err := NewNotificationService(db, nil, WithSecretCipher(failingCipher{})).RegisterWebPushSubscription("u1", input)
	require.Error(t, err, "a new subscription is refused when the auth secret cannot be sealed")

	_, _, err = NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t))).RegisterWebPushSubscription("u1", input)
	require.NoError(t, err)
	_, _, err = NewNotificationService(db, nil, WithSecretCipher(failingCipher{})).RegisterWebPushSubscription("u1", input)
	assert.Error(t, err, "a re-registration is refused when the auth secret cannot be sealed")
}

func TestOpenSubscriptionAuth_UnreadableValueIsReported(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil, WithSecretCipher(failingCipher{}))
	_, err := svc.openSubscriptionAuth(models.WebPushSubscription{AuthEnc: "not-a-ciphertext", SubscriptionKeyVersion: 1})
	assert.Error(t, err)
}

func TestDispatchWebPush_UnreadableSubscriptionIsSkippedWithoutFailureCount(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.WebPushSubscription{}))
	provider := models.NotificationProvider{Name: "Push", Type: "webpush", LegacyToken: "vapid-private", ServiceConfig: `{"vapid_public_key":"pub","vapid_subject":"mailto:a@example.test"}`, Template: "minimal", Enabled: true}
	require.NoError(t, db.Create(&provider).Error)
	sub := models.WebPushSubscription{ProviderID: provider.ID, UserID: "u1", Endpoint: "https://push.example.test/skip", P256dh: "p256dh-key", AuthEnc: "not-a-ciphertext", SubscriptionKeyVersion: 1}
	require.NoError(t, db.Create(&sub).Error)

	NewNotificationService(db, nil, WithSecretCipher(failingCipher{})).dispatchWebPushViaNotify(context.Background(), provider, "test", "Title", "Message", map[string]any{})

	var after models.WebPushSubscription
	require.NoError(t, db.First(&after, "id = ?", sub.ID).Error)
	assert.Zero(t, after.FailureCount, "a subscription that cannot be opened is not counted as a failed send")
}
