package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
)

// TestSecurityNotificationsPUT_GotifyURLBodyAnswersGone pins the retired settings endpoint contract
// for a Gotify destination body: every administrator request gets 410 with the fixed error body,
// and no provider row is written. Gotify destinations are managed on the provider page.
func TestSecurityNotificationsPUT_GotifyURLBodyAnswersGone(t *testing.T) {
	db := SetupCompatibilityTestDB(t)
	handler := NewSecurityNotificationHandler(services.NewEnhancedSecurityNotificationService(db))

	body := []byte(`{"gotify_url":"https://gotify.example.com","gotify_token":"token-value"}`)

	for name, serve := range map[string]gin.HandlerFunc{
		"canonical": handler.UpdateSettings,
		"alias":     handler.DeprecatedUpdateSettings,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			setAdminContext(c)
			c.Request = httptest.NewRequest(http.MethodPut, "/api/v1/notifications/settings/security", bytes.NewBuffer(body))
			c.Request.Header.Set("Content-Type", "application/json")

			serve(c)

			assert.Equal(t, http.StatusGone, w.Code)
			var response map[string]string
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, "legacy_security_settings_deprecated", response["error"])
			assert.Equal(t, "Use provider Notification Events.", response["message"])
			assert.Equal(t, "LEGACY_SECURITY_SETTINGS_DEPRECATED", response["code"])
		})
	}

	var count int64
	require.NoError(t, db.Model(&models.NotificationProvider{}).Count(&count).Error)
	assert.Zero(t, count, "the retired endpoint must not create a provider")
}
