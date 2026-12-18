package services

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestProviderValidationError_ErrorAndUnwrap(t *testing.T) {
	inner := errors.New("invalid Discord webhook URL: host not allowed")
	withCause := &ProviderValidationError{Message: legacyProviderValidationMessage, Err: inner}
	assert.Equal(t, "Notification provider validation failed: invalid Discord webhook URL: host not allowed", withCause.Error())
	assert.ErrorIs(t, withCause, inner)

	withoutCause := &ProviderValidationError{Field: "token", Message: "Enter the key again"}
	assert.Equal(t, "Enter the key again", withoutCause.Error())
	assert.NoError(t, withoutCause.Unwrap())
}

func TestProviderValidationError_MatchableWhenWrapped(t *testing.T) {
	wrapped := fmt.Errorf("create: %w", &ProviderValidationError{Message: legacyProviderValidationMessage})

	var validationErr *ProviderValidationError
	require.True(t, errors.As(wrapped, &validationErr))
	assert.Equal(t, legacyProviderValidationMessage, validationErr.Message)
	assert.Empty(t, validationErr.Field)
}

func TestCreateProvider_LegacyValidationSourcesAreWrapped(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))
	svc := NewNotificationService(db, nil)

	tests := []struct {
		name     string
		provider models.NotificationProvider
	}{
		{
			name: "custom template",
			provider: models.NotificationProvider{
				Name: "bad", Type: "discord", URL: "https://discord.com/api/webhooks/1/a",
				Template: "custom", Config: `{"broken": "{{.Title"}`,
			},
		},
		{
			name: "discord url",
			provider: models.NotificationProvider{
				Name: "bad", Type: "discord", URL: "https://203.0.113.10/api/webhooks/1/a",
			},
		},
		{
			name: "slack url",
			provider: models.NotificationProvider{ // #nosec G101 -- test fixture with a non-functional webhook URL
				Name: "bad", Type: "slack", Token: "https://example.com/not-slack",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := tt.provider
			err := svc.CreateProvider(&provider)
			require.Error(t, err)

			var validationErr *ProviderValidationError
			require.True(t, errors.As(err, &validationErr), "error must be a ProviderValidationError: %v", err)
			assert.Equal(t, legacyProviderValidationMessage, validationErr.Message)
			assert.Empty(t, validationErr.Field)
		})
	}
}

func TestUpdateProvider_LegacyValidationSourcesAreWrapped(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))
	svc := NewNotificationService(db, nil)

	existing := models.NotificationProvider{
		Name: "ok", Type: "discord", URL: "https://discord.com/api/webhooks/1/a", Template: "minimal",
	}
	require.NoError(t, svc.CreateProvider(&existing))

	update := existing
	update.Template = "custom"
	update.Config = `{"broken": "{{.Title"}`
	err := svc.UpdateProvider(&update)
	require.Error(t, err)

	var validationErr *ProviderValidationError
	require.True(t, errors.As(err, &validationErr), "error must be a ProviderValidationError: %v", err)
	assert.Equal(t, legacyProviderValidationMessage, validationErr.Message)
	assert.Empty(t, validationErr.Field)
}

// TestCreateProvider_UnwrappedErrorsStayPlain pins F9: a Slack create without a webhook URL is not a
// validation error today (it answers 500), so it must not be wrapped.
func TestCreateProvider_UnwrappedErrorsStayPlain(t *testing.T) {
	db := setupNotificationTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Setting{}))
	svc := NewNotificationService(db, nil)

	provider := models.NotificationProvider{Name: "no url", Type: "slack"}
	err := svc.CreateProvider(&provider)
	require.EqualError(t, err, "slack webhook URL is required")

	var validationErr *ProviderValidationError
	assert.False(t, errors.As(err, &validationErr))
}
