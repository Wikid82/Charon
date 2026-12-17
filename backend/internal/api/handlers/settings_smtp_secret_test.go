package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/crypto/cryptotest"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// postSettingsJSON sends body to the router and returns the recorder.
func postSettingsJSON(t *testing.T, router http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, err := http.NewRequest(method, path, bytes.NewBuffer(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	return w
}

func TestSettingsHandler_UpdateSetting_RefusesSMTPPasswordKeys(t *testing.T) {
	for _, key := range []string{"smtp_password", "smtp_password_enc"} {
		t.Run(key, func(t *testing.T) {
			db := setupSettingsTestDB(t)
			router := newAdminRouter()
			router.POST("/settings", handlers.NewSettingsHandler(db).UpdateSetting)

			w := postSettingsJSON(t, router, http.MethodPost, "/settings", map[string]string{"key": key, "value": "typed-elsewhere"})

			assert.Equal(t, http.StatusBadRequest, w.Code)
			var response map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, "use_typed_smtp_settings_endpoint", response["error_code"])
			var count int64
			db.Model(&models.Setting{}).Where("key = ?", key).Count(&count)
			assert.Equal(t, int64(0), count, "the generic endpoint never writes an SMTP password key")
		})
	}
}

func TestSettingsHandler_PatchConfig_RefusesSMTPPasswordKeys(t *testing.T) {
	db := setupSettingsTestDB(t)
	router := newAdminRouter()
	router.PATCH("/config", handlers.NewSettingsHandler(db).PatchConfig)

	w := postSettingsJSON(t, router, http.MethodPatch, "/config", map[string]any{"smtp_password_enc": "typed-elsewhere"})

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, "use_typed_smtp_settings_endpoint", response["error_code"])
}

func TestSettingsHandler_GetSettings_MasksSMTPPasswordCiphertext(t *testing.T) {
	db := setupSettingsTestDB(t)
	const ciphertext = "ciphertext-fixture-value"
	require.NoError(t, db.Create(&models.Setting{Key: "smtp_password_enc", Value: ciphertext, Category: "smtp", Type: "string"}).Error)
	router := newAdminRouter()
	router.GET("/settings", handlers.NewSettingsHandler(db).GetSettings)

	w := postSettingsJSON(t, router, http.MethodGet, "/settings", nil)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), ciphertext)
	assert.True(t, strings.Contains(w.Body.String(), "smtp_password_enc"))
}

func TestSettingsHandler_UpdateSMTPConfig_UnreadableStoredPasswordAnswers500(t *testing.T) {
	handler, db := setupSettingsHandlerWithMail(t)
	require.NoError(t, db.Create(&models.Setting{Key: "smtp_password_enc", Value: "ciphertext-fixture-value", Category: "smtp", Type: "string"}).Error)
	router := newAdminRouter()
	router.POST("/settings/smtp", handler.UpdateSMTPConfig)

	w := postSettingsJSON(t, router, http.MethodPost, "/settings/smtp", map[string]any{
		"host": "smtp.example.test", "port": 587, "from_address": "ops@example.test", "password": "********", "encryption": "starttls",
	})

	assert.Equal(t, http.StatusInternalServerError, w.Code, "a masked resend cannot keep a password that no key opens")
}

// TestSettingsHandler_UpdateSMTPConfig_MaskedResendKeepsStoredPasswordUnderKey checks that a masked
// password in a resend keeps the stored password when a key is configured: the answer is a success
// and the stored password still opens to the same value.
func TestSettingsHandler_UpdateSMTPConfig_MaskedResendKeepsStoredPasswordUnderKey(t *testing.T) {
	db := setupSettingsTestDB(t)
	key, err := crypto.GenerateNewKey()
	require.NoError(t, err)
	svc, err := crypto.NewEncryptionService(key)
	require.NoError(t, err)
	mail := services.NewMailService(db, services.WithMailSecretCipher(cryptotest.SingleKey(svc)))
	require.NoError(t, mail.SaveSMTPConfig(&services.SMTPConfig{
		Host: "smtp.example.test", Port: 587, FromAddress: "ops@example.test", Encryption: "starttls", Password: "smtp-secret",
	}))
	handler := handlers.NewSettingsHandler(db)
	handler.MailService = mail
	router := newAdminRouter()
	router.POST("/settings/smtp", handler.UpdateSMTPConfig)

	w := postSettingsJSON(t, router, http.MethodPost, "/settings/smtp", map[string]any{
		"host": "smtp.example.test", "port": 587, "from_address": "ops@example.test", "password": "********", "encryption": "starttls",
	})

	require.Equal(t, http.StatusOK, w.Code)
	config, err := mail.GetSMTPConfig()
	require.NoError(t, err)
	assert.Equal(t, "smtp-secret", config.Password)
}
