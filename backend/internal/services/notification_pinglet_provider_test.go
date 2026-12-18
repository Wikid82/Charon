package services

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

const testPingletKey = "pinglet_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func pingletProviderInput(topic string) models.NotificationProvider {
	return models.NotificationProvider{
		Name:     "Pinglet alerts",
		Type:     "pinglet",
		URL:      "https://attacker.example/ignored",
		Token:    testPingletKey,
		Template: "minimal",
		Enabled:  true,
		Pinglet:  &models.PingletSettings{Namespace: "acme", Topic: topic, Priority: "URGENT"},
	}
}

// createdPingletProvider creates a Pinglet provider through the service and returns it with the service.
func createdPingletProvider(t *testing.T) (*NotificationService, *models.NotificationProvider) {
	t.Helper()
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))
	provider := pingletProviderInput("alerts")
	require.NoError(t, svc.CreateProvider(&provider))
	return svc, &provider
}

func storedPingletConfig(t *testing.T, provider *models.NotificationProvider) pingletServiceConfig {
	t.Helper()
	var cfg pingletServiceConfig
	require.NoError(t, json.Unmarshal([]byte(provider.ServiceConfig), &cfg))
	return cfg
}

func TestCreateProvider_PingletStoresTypedSettingsAndSealsTheKey(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil, WithSecretCipher(storedSecretCipher(t)))

	provider := pingletProviderInput("alerts")
	require.NoError(t, svc.CreateProvider(&provider))

	assert.Equal(t, pingletServiceConfig{Namespace: "acme", Topic: "alerts", Priority: "urgent"}, storedPingletConfig(t, &provider))
	assert.Equal(t, "https://pinglet.dev/acme/alerts", provider.URL, "client URL is ignored and replaced by the display URL")

	raw := readRawProviderSecret(t, db, provider.ID)
	assert.Empty(t, raw.Token)
	assert.NotEmpty(t, raw.TokenEnc)
	assert.NotContains(t, raw.TokenEnc, testPingletKey)
	assert.NotContains(t, provider.ServiceConfig, testPingletKey)
	assert.NotContains(t, provider.URL, testPingletKey)
}

func TestCreateProvider_PingletRequiresSettings(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Pinglet = nil

	requireValidationField(t, svc.CreateProvider(&provider), "pinglet")
}

func TestCreateProvider_PingletRequiresAKey(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Token = ""

	requireValidationField(t, svc.CreateProvider(&provider), "token")
}

func TestCreateProvider_PingletRejectsInvalidTopic(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("Bad Topic")

	requireValidationField(t, svc.CreateProvider(&provider), "pinglet.topic")
}

func TestCreateProvider_PingletCustomTemplateWithoutMessageIsRejected(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Template = "custom"
	provider.Config = `{"title": "{{.Title}}"}`

	requireValidationField(t, svc.CreateProvider(&provider), "config")
}

func TestCreateProvider_PingletCustomTemplateWithValidPayloadIsAccepted(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Template = "custom"
	provider.Config = `{"message": "{{.Body}}", "priority": "urgent"}`

	require.NoError(t, svc.CreateProvider(&provider))
}

func TestCreateProvider_PingletCustomTemplateWithoutConfigIsRejected(t *testing.T) {
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Template = "custom"
	provider.Config = "  "

	requireValidationField(t, svc.CreateProvider(&provider), "config")
}

func TestCreateProvider_PingletRejectsBaseURLBlockedByNetworkCheck(t *testing.T) {
	stubPingletBaseURLValidator(t, errors.New("lookup failed"))
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.Pinglet.BaseURL = "https://pinglet.example"

	requireValidationField(t, svc.CreateProvider(&provider), "pinglet.base_url")
}

func TestCreateProvider_PingletServiceConfigIsBuiltOnlyFromTheTypedSettings(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc := NewNotificationService(setupNotificationTestDB(t), nil)
	provider := pingletProviderInput("alerts")
	provider.ServiceConfig = `{"namespace":"evil","topic":"evil"}`

	require.NoError(t, svc.CreateProvider(&provider))
	assert.Equal(t, "acme", storedPingletConfig(t, &provider).Namespace)
}

func TestCreateProvider_NonPingletKeepsPresetServiceConfig(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	const preset = `{"vapid_public_key":"pub","vapid_subject":"mailto:ops@example.com"}`

	provider := models.NotificationProvider{
		Name: "Preset", Type: "gotify", URL: "https://gotify.example.test",
		Token: "gotify-token", Template: "minimal", Enabled: true, ServiceConfig: preset,
	}
	require.NoError(t, svc.CreateProvider(&provider))

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	assert.Equal(t, preset, stored.ServiceConfig)
}

func TestCreateProvider_PingletIgnoresPingletObjectForOtherTypes(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	provider := models.NotificationProvider{
		Name: "Discord", Type: "discord", URL: "https://discord.com/api/webhooks/1/a",
		Template: "minimal", Enabled: true, Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
	}
	require.NoError(t, svc.CreateProvider(&provider))

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	assert.Empty(t, stored.ServiceConfig)
}

func TestUpdateProvider_PingletKeepsKeyWhenHostIsUnchanged(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc, created := createdPingletProvider(t)

	update := models.NotificationProvider{
		ID: created.ID, Name: "Renamed", Enabled: true, Template: "minimal",
		Pinglet: &models.PingletSettings{Namespace: "other", Topic: "new-topic", Level: "warning"},
	}
	require.NoError(t, svc.UpdateProvider(&update))

	assert.Equal(t, pingletServiceConfig{Namespace: "other", Topic: "new-topic", Level: "warning"}, storedPingletConfig(t, &update))
	assert.Equal(t, "https://pinglet.dev/other/new-topic", update.URL)

	var stored models.NotificationProvider
	require.NoError(t, svc.DB.First(&stored, "id = ?", created.ID).Error)
	assert.Equal(t, "https://pinglet.dev/other/new-topic", stored.URL)
	key, err := svc.openProviderToken(stored)
	require.NoError(t, err)
	assert.Equal(t, testPingletKey, key, "stored key is kept when only the namespace or topic changes")
}

func TestUpdateProvider_PingletHostChangeWithoutKeyIsRejected(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc, created := createdPingletProvider(t)

	update := models.NotificationProvider{
		ID: created.ID, Name: "Moved", Enabled: true, Template: "minimal",
		Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://pinglet.example"},
	}
	err := svc.UpdateProvider(&update)
	requireValidationField(t, err, "token")
	assert.Contains(t, err.Error(), "Enter the API key again when changing the server URL")

	var stored models.NotificationProvider
	require.NoError(t, svc.DB.First(&stored, "id = ?", created.ID).Error)
	assert.Equal(t, "https://pinglet.dev/acme/alerts", stored.URL, "a rejected update changes nothing")
}

func TestUpdateProvider_PingletHostChangeWithNewKeySucceeds(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc, created := createdPingletProvider(t)
	const newKey = "pinglet_fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

	update := models.NotificationProvider{
		ID: created.ID, Name: "Moved", Enabled: true, Template: "minimal", Token: newKey,
		Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://pinglet.example"},
	}
	require.NoError(t, svc.UpdateProvider(&update))

	var stored models.NotificationProvider
	require.NoError(t, svc.DB.First(&stored, "id = ?", created.ID).Error)
	key, err := svc.openProviderToken(stored)
	require.NoError(t, err)
	assert.Equal(t, newKey, key)
	assert.Equal(t, "https://pinglet.example/acme/alerts", stored.URL)
}

func TestUpdateProvider_PingletReplacementKeyIsValidated(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc, created := createdPingletProvider(t)

	update := models.NotificationProvider{
		ID: created.ID, Enabled: true, Template: "minimal", Token: "has space",
		Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
	}
	requireValidationField(t, svc.UpdateProvider(&update), "token")
}

func TestUpdateProvider_PingletWithCorruptStoredConfigRequiresKey(t *testing.T) {
	stubPingletBaseURLValidator(t, nil)
	svc, created := createdPingletProvider(t)
	require.NoError(t, svc.DB.Model(&models.NotificationProvider{}).Where("id = ?", created.ID).Update("service_config", "{corrupt").Error)

	update := models.NotificationProvider{
		ID: created.ID, Enabled: true, Template: "minimal",
		Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts"},
	}
	requireValidationField(t, svc.UpdateProvider(&update), "token")
}

func TestUpdateProvider_PingletRequiresSettings(t *testing.T) {
	svc, created := createdPingletProvider(t)

	update := models.NotificationProvider{ID: created.ID, Enabled: true, Template: "minimal"}
	requireValidationField(t, svc.UpdateProvider(&update), "pinglet")
}

func TestUpdateProvider_PingletRejectsInvalidSettingsBeforeWriting(t *testing.T) {
	svc, created := createdPingletProvider(t)

	update := models.NotificationProvider{
		ID: created.ID, Enabled: true, Template: "minimal",
		Pinglet: &models.PingletSettings{Namespace: "bad ns", Topic: "alerts"},
	}
	requireValidationField(t, svc.UpdateProvider(&update), "pinglet.namespace")

	var stored models.NotificationProvider
	require.NoError(t, svc.DB.First(&stored, "id = ?", created.ID).Error)
	assert.Equal(t, "acme", storedPingletConfig(t, &stored).Namespace)
}

func TestUpdateProvider_NonPingletDoesNotWriteServiceConfig(t *testing.T) {
	db := setupNotificationTestDB(t)
	svc := NewNotificationService(db, nil)
	provider := models.NotificationProvider{
		Name: "Gotify", Type: "gotify", URL: "https://gotify.example.test",
		Token: "gotify-token", Template: "minimal", Enabled: true,
	}
	require.NoError(t, svc.CreateProvider(&provider))
	require.NoError(t, db.Model(&models.NotificationProvider{}).Where("id = ?", provider.ID).Update("service_config", `{"kept":true}`).Error)

	update := models.NotificationProvider{ID: provider.ID, Name: "Renamed", URL: "https://gotify.example.test", Template: "minimal", Enabled: true}
	require.NoError(t, svc.UpdateProvider(&update))

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provider.ID).Error)
	assert.Equal(t, "Renamed", stored.Name)
	assert.Equal(t, `{"kept":true}`, stored.ServiceConfig)
}

func TestUpdateProvider_WebPushRowKeepsItsServiceConfig(t *testing.T) {
	db := setupWebPushServiceTestDB(t)
	svc := NewNotificationService(db, nil)
	provisioned, err := svc.ProvisionWebPush("Browser Push", "mailto:ops@example.com")
	require.NoError(t, err)
	before := provisioned.ServiceConfig
	require.NotEmpty(t, before)

	update := models.NotificationProvider{ID: provisioned.ID, Name: "Renamed Push", Template: "minimal", Enabled: true}
	require.NoError(t, svc.UpdateProvider(&update))

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", provisioned.ID).Error)
	assert.Equal(t, "Renamed Push", stored.Name)
	assert.Equal(t, before, stored.ServiceConfig)
	assert.False(t, strings.Contains(stored.ServiceConfig, testPingletKey))
}

func TestProvisionWebPush_StoresAndReadsServiceConfigAfterPingletSupport(t *testing.T) {
	svc := NewNotificationService(setupWebPushServiceTestDB(t), nil)

	provisioned, err := svc.ProvisionWebPush("Browser Push", "mailto:ops@example.com")
	require.NoError(t, err)

	var cfg webpushServiceConfig
	require.NoError(t, json.Unmarshal([]byte(provisioned.ServiceConfig), &cfg))
	assert.NotEmpty(t, cfg.VAPIDPublicKey)
	assert.Equal(t, "mailto:ops@example.com", cfg.VAPIDSubject)

	publicKey, err := svc.GetWebPushVAPIDPublicKey()
	require.NoError(t, err)
	assert.Equal(t, cfg.VAPIDPublicKey, publicKey)
}
