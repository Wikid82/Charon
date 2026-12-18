package models_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

func TestNotificationProvider_BeforeCreate(t *testing.T) {
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	provider := models.NotificationProvider{
		Name: "Test",
	}
	err := db.Create(&provider).Error
	require.NoError(t, err)

	assert.NotEmpty(t, provider.ID)
	// Check default template is minimal if Config is empty
	assert.Equal(t, "minimal", provider.Template)

	// If Config is present, Template default should be 'custom'
	provider2 := models.NotificationProvider{
		Name:   "Test2",
		Config: `{"custom":"ok"}`,
	}
	err = db.Create(&provider2).Error
	require.NoError(t, err)
	assert.Equal(t, "custom", provider2.Template)
}

func TestNotificationProvider_PingletIsComputedAndNotPersisted(t *testing.T) {
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}))

	assert.False(t, db.Migrator().HasColumn(&models.NotificationProvider{}, "Pinglet"),
		"pinglet is a computed view of service_config and must not be a column")
}

func TestNotificationProvider_PingletJSONUsesSnakeCaseTags(t *testing.T) {
	provider := models.NotificationProvider{
		Type:    "pinglet",
		Pinglet: &models.PingletSettings{Namespace: "acme", Topic: "alerts", BaseURL: "https://p.example", Priority: "urgent", Level: "info"},
	}

	body, err := json.Marshal(provider)
	require.NoError(t, err)

	var decoded struct {
		Pinglet map[string]any `json:"pinglet"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	assert.Equal(t, map[string]any{
		"namespace": "acme",
		"topic":     "alerts",
		"base_url":  "https://p.example",
		"priority":  "urgent",
		"level":     "info",
	}, decoded.Pinglet)
}

func TestNotificationProvider_PingletOmittedWhenAbsent(t *testing.T) {
	body, err := json.Marshal(models.NotificationProvider{Type: "discord"})
	require.NoError(t, err)
	assert.NotContains(t, string(body), `"pinglet"`)
}
