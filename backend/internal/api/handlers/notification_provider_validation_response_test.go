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
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// legacyValidationBody is the exact response every pre-existing validation failure returns.
// It has no "field" key, and no request_id because the test router sets none.
const legacyValidationBody = `{"category":"validation","code":"PROVIDER_VALIDATION_FAILED","error":"Notification provider validation failed"}`

const validSlackWebhook = "https://hooks.slack.com/services/T1234567890/B1234567890/XXXXXXXXXXXXXXXXXXXX"

func sendProviderJSON(t *testing.T, r http.Handler, method, path string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func assertLegacyValidationResponse(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.JSONEq(t, legacyValidationBody, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotContains(t, body, "field")
}

const brokenCustomTemplate = `{"broken": "{{.Title"}`

// newProviderValidationRouter serves the provider create and update routes as an admin, backed by a
// fresh in-memory database.
func newProviderValidationRouter(t *testing.T) http.Handler {
	t.Helper()
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.NotificationProvider{}, &models.Notification{}, &models.Setting{}))
	handler := NewNotificationProviderHandler(services.NewNotificationService(db, nil))

	r := gin.New()
	r.Use(func(c *gin.Context) {
		setAdminContext(c)
		c.Next()
	})
	providers := r.Group("/api/v1/notifications/providers")
	providers.POST("", handler.Create)
	providers.PUT("/:id", handler.Update)
	return r
}

func TestNotificationProviderHandler_CreateLegacyValidationResponses(t *testing.T) {
	tests := []struct {
		name    string
		payload map[string]any
	}{
		{
			name: "custom template",
			payload: map[string]any{
				"name": "bad", "type": "discord", "url": "https://discord.com/api/webhooks/1/a",
				"template": "custom", "config": brokenCustomTemplate,
			},
		},
		{
			name: "discord url",
			payload: map[string]any{
				"name": "bad", "type": "discord", "url": "https://203.0.113.10/api/webhooks/1/a",
			},
		},
		{
			name: "slack url",
			payload: map[string]any{ // #nosec G101 -- test fixture with a non-functional webhook URL
				"name": "bad", "type": "slack", "token": "https://example.com/not-slack",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newProviderValidationRouter(t)
			w := sendProviderJSON(t, r, http.MethodPost, "/api/v1/notifications/providers", tt.payload)
			assertLegacyValidationResponse(t, w)
		})
	}
}

func TestNotificationProviderHandler_UpdateLegacyValidationResponses(t *testing.T) {
	tests := []struct {
		name    string
		create  map[string]any
		replace map[string]any
	}{
		{
			name:   "custom template",
			create: map[string]any{"name": "ok", "type": "discord", "url": "https://discord.com/api/webhooks/1/a", "template": "minimal"},
			replace: map[string]any{
				"name": "ok", "type": "discord", "url": "https://discord.com/api/webhooks/1/a",
				"template": "custom", "config": brokenCustomTemplate,
			},
		},
		{
			name:    "discord url",
			create:  map[string]any{"name": "ok", "type": "discord", "url": "https://discord.com/api/webhooks/1/a", "template": "minimal"},
			replace: map[string]any{"name": "ok", "type": "discord", "url": "https://203.0.113.10/api/webhooks/1/a"},
		},
		{
			name:    "slack url",
			create:  map[string]any{"name": "ok", "type": "slack", "token": validSlackWebhook},
			replace: map[string]any{"name": "ok", "type": "slack", "token": "https://example.com/not-slack"}, // #nosec G101 -- test fixture with a non-functional webhook URL
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newProviderValidationRouter(t)
			created := sendProviderJSON(t, r, http.MethodPost, "/api/v1/notifications/providers", tt.create)
			require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
			var provider models.NotificationProvider
			require.NoError(t, json.Unmarshal(created.Body.Bytes(), &provider))

			w := sendProviderJSON(t, r, http.MethodPut, "/api/v1/notifications/providers/"+provider.ID, tt.replace)
			assertLegacyValidationResponse(t, w)
		})
	}
}

func TestNotificationProviderHandler_CreateSlackWithoutURLStaysServerError(t *testing.T) {
	r := newProviderValidationRouter(t)
	w := sendProviderJSON(t, r, http.MethodPost, "/api/v1/notifications/providers", map[string]any{
		"name": "no url", "type": "slack",
	})
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "PROVIDER_CREATE_FAILED")
}

func TestRespondProviderValidationError_FieldOnlyWhenSet(t *testing.T) {
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	respondProviderValidationError(c, &services.ProviderValidationError{Message: "no field"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.JSONEq(t, `{"category":"validation","code":"PROVIDER_VALIDATION_FAILED","error":"no field"}`, w.Body.String())

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	respondProviderValidationError(c, &services.ProviderValidationError{Field: "token", Message: "with field"})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.JSONEq(t, `{"category":"validation","code":"PROVIDER_VALIDATION_FAILED","error":"with field","field":"token"}`, w.Body.String())
}

func TestPresentProvider_HidesCredentialAndReportsStoredState(t *testing.T) {
	stored := models.NotificationProvider{Token: "secret", LegacyToken: "secret"}
	presentProvider(&stored)
	assert.True(t, stored.HasToken)
	assert.Empty(t, stored.Token)

	empty := models.NotificationProvider{}
	presentProvider(&empty)
	assert.False(t, empty.HasToken)
	assert.Empty(t, empty.Token)
}
