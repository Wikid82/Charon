package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

const pingletHandlerTestKey = "pinglet_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// setupPingletProviderRouter serves the provider endpoints for the given role.
func setupPingletProviderRouter(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db := handlers.OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Notification{}))

	handler := handlers.NewNotificationProviderHandler(services.NewNotificationService(db, nil))
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Set("userID", uint(1))
		c.Next()
	})
	providers := r.Group("/api/v1/notifications/providers")
	providers.GET("", handler.List)
	providers.POST("", handler.Create)
	providers.PUT("/:id", handler.Update)
	return r, db
}

func pingletRequestBody(overrides map[string]any) map[string]any {
	body := map[string]any{
		"name":     "Pinglet alerts",
		"type":     "pinglet",
		"token":    pingletHandlerTestKey,
		"template": "minimal",
		"enabled":  true,
		"pinglet": map[string]any{
			"namespace": "acme",
			"topic":     "charon-alerts",
			"priority":  "urgent",
			"level":     "warning",
		},
	}
	for key, value := range overrides {
		body[key] = value
	}
	return body
}

func performProviderRequest(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return out
}

func TestNotificationProviderHandler_CreatePinglet_ReturnsTypedSettingsWithoutTheKey(t *testing.T) {
	r, _ := setupPingletProviderRouter(t)

	w := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(nil))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	body := decodeBody(t, w)
	assert.Equal(t, true, body["has_token"])
	assert.NotContains(t, body, "token")
	assert.Equal(t, "https://pinglet.dev/acme/charon-alerts", body["url"])
	assert.Equal(t, map[string]any{
		"namespace": "acme",
		"topic":     "charon-alerts",
		"base_url":  "",
		"priority":  "urgent",
		"level":     "warning",
	}, body["pinglet"])
	assert.NotContains(t, w.Body.String(), pingletHandlerTestKey)
}

func TestNotificationProviderHandler_CreatePinglet_IgnoresClientURLAndServiceConfig(t *testing.T) {
	r, db := setupPingletProviderRouter(t)

	body := pingletRequestBody(map[string]any{
		"url":            "https://attacker.example/steal",
		"service_config": `{"namespace":"evil","topic":"evil"}`,
	})
	w := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "name = ?", "Pinglet alerts").Error)
	assert.Equal(t, "https://pinglet.dev/acme/charon-alerts", stored.URL)
	assert.Contains(t, stored.ServiceConfig, `"namespace":"acme"`)
	assert.NotContains(t, stored.ServiceConfig, "evil")
}

func TestNotificationProviderHandler_CreatePinglet_ValidationErrorsNameTheField(t *testing.T) {
	tests := []struct {
		name    string
		body    map[string]any
		field   string
		message string
	}{
		{
			name:    "missing pinglet object",
			body:    map[string]any{"pinglet": nil},
			field:   "pinglet",
			message: "Pinglet settings are required",
		},
		{
			name:    "bad namespace",
			body:    map[string]any{"pinglet": map[string]any{"namespace": "a/b", "topic": "alerts"}},
			field:   "pinglet.namespace",
			message: "Namespace must be 1-128 characters of letters, digits, '.', '_', '~' or '-', and not '.' or '..'",
		},
		{
			name:    "bad topic",
			body:    map[string]any{"pinglet": map[string]any{"namespace": "acme", "topic": "Bad Topic"}},
			field:   "pinglet.topic",
			message: "Topic must be 1-32 characters of a-z, 0-9, '-' or '_', starting and ending with a letter or digit",
		},
		{
			name:    "bad priority does not echo the value",
			body:    map[string]any{"pinglet": map[string]any{"namespace": "acme", "topic": "alerts", "priority": "LoudValue"}},
			field:   "pinglet.priority",
			message: "Priority must be silent, normal or urgent",
		},
		{
			name:    "missing key",
			body:    map[string]any{"token": ""},
			field:   "token",
			message: "API key is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := setupPingletProviderRouter(t)

			w := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(tt.body))
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

			body := decodeBody(t, w)
			assert.Equal(t, "PROVIDER_VALIDATION_FAILED", body["code"])
			assert.Equal(t, "validation", body["category"])
			assert.Equal(t, tt.field, body["field"])
			assert.Equal(t, tt.message, body["error"])
			assert.NotContains(t, w.Body.String(), "LoudValue")
		})
	}
}

func TestNotificationProviderHandler_LegacyValidationOmitsField(t *testing.T) {
	r, _ := setupPingletProviderRouter(t)

	body := map[string]any{
		"name": "Bad Discord", "type": "discord", "url": "https://203.0.113.10/api/webhooks/1/a",
		"template": "minimal", "enabled": true,
	}
	w := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", body)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	decoded := decodeBody(t, w)
	assert.NotContains(t, decoded, "field", "existing validation responses keep their shape")
	assert.Equal(t, "Notification provider validation failed", decoded["error"])
}

func TestNotificationProviderHandler_UpdatePinglet_KeepsKeyAndRefreshesSettings(t *testing.T) {
	r, db := setupPingletProviderRouter(t)
	created := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(nil))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	id := decodeBody(t, created)["id"].(string)

	update := pingletRequestBody(map[string]any{
		"token":   "",
		"pinglet": map[string]any{"namespace": "acme", "topic": "new-topic", "level": "error"},
	})
	w := performProviderRequest(t, r, http.MethodPut, "/api/v1/notifications/providers/"+id, update)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	body := decodeBody(t, w)
	assert.Equal(t, true, body["has_token"])
	assert.Equal(t, "https://pinglet.dev/acme/new-topic", body["url"])
	assert.Equal(t, "new-topic", body["pinglet"].(map[string]any)["topic"])
	assert.NotContains(t, w.Body.String(), pingletHandlerTestKey)

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "id = ?", id).Error)
	assert.True(t, stored.HasStoredToken(), "the stored key survives an update without a key")
}

func TestNotificationProviderHandler_UpdatePinglet_HostChangeWithoutKeyNamesToken(t *testing.T) {
	r, _ := setupPingletProviderRouter(t)
	created := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(nil))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	id := decodeBody(t, created)["id"].(string)

	// An IP literal is answered without DNS and is a public address, so the host change itself is what is tested.
	update := pingletRequestBody(map[string]any{
		"token":   "",
		"pinglet": map[string]any{"namespace": "acme", "topic": "charon-alerts", "base_url": "https://100.64.0.1"},
	})
	w := performProviderRequest(t, r, http.MethodPut, "/api/v1/notifications/providers/"+id, update)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	body := decodeBody(t, w)
	assert.Equal(t, "token", body["field"])
	assert.Equal(t, "Enter the API key again when changing the server URL", body["error"])
}

func TestNotificationProviderHandler_PingletIgnoredForOtherTypes(t *testing.T) {
	r, db := setupPingletProviderRouter(t)

	body := map[string]any{
		"name": "Discord", "type": "discord", "url": "https://discord.com/api/webhooks/1/a",
		"template": "minimal", "enabled": true,
		"pinglet": map[string]any{"namespace": "acme", "topic": "alerts"},
	}
	w := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", body)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.NotContains(t, decodeBody(t, w), "pinglet")

	var stored models.NotificationProvider
	require.NoError(t, db.First(&stored, "name = ?", "Discord").Error)
	assert.Empty(t, stored.ServiceConfig, "a pinglet object on another type writes no service_config")
}

func TestNotificationProviderHandler_ListRedactsPingletSettingsForNonAdmins(t *testing.T) {
	adminRouter, db := setupPingletProviderRouter(t)
	created := performProviderRequest(t, adminRouter, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(nil))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	// Same database, non-admin caller.
	userHandler := handlers.NewNotificationProviderHandler(services.NewNotificationService(db, nil))
	userRouter := gin.New()
	userRouter.Use(func(c *gin.Context) {
		c.Set("role", "user")
		c.Set("userID", uint(2))
		c.Next()
	})
	userRouter.GET("/api/v1/notifications/providers", userHandler.List)

	w := performProviderRequest(t, userRouter, http.MethodGet, "/api/v1/notifications/providers", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var rows []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	row := rows[0]
	assert.NotContains(t, row, "pinglet")
	assert.NotContains(t, row, "url")
	assert.NotContains(t, row, "service_config")
	assert.Equal(t, true, row["has_url"])
	assert.Equal(t, true, row["has_token"])
	assert.NotContains(t, w.Body.String(), pingletHandlerTestKey)
	assert.NotContains(t, w.Body.String(), "charon-alerts")
}

func TestNotificationProviderHandler_ListReturnsPingletSettingsForAdmins(t *testing.T) {
	r, _ := setupPingletProviderRouter(t)
	created := performProviderRequest(t, r, http.MethodPost, "/api/v1/notifications/providers", pingletRequestBody(nil))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	w := performProviderRequest(t, r, http.MethodGet, "/api/v1/notifications/providers", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var rows []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rows))
	require.Len(t, rows, 1)
	assert.Equal(t, "acme", rows[0]["pinglet"].(map[string]any)["namespace"])
	assert.Equal(t, true, rows[0]["has_token"])
	assert.NotContains(t, w.Body.String(), pingletHandlerTestKey)
}
