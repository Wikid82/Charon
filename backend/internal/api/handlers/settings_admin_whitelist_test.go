package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/models"
)

const singleAdminIP = "192.0.2.10"

func postAdminWhitelistSetting(t *testing.T, value string) *httptest.ResponseRecorder {
	t.Helper()
	db := setupSettingsTestDB(t)
	handler := handlers.NewSettingsHandler(db)
	router := newAdminRouter()
	router.POST("/settings", handler.UpdateSetting)

	body, err := json.Marshal(map[string]string{"key": "security.admin_whitelist", "value": value})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, err := http.NewRequest(http.MethodPost, "/settings", bytes.NewBuffer(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	return w
}

func TestSettingsHandler_UpdateSetting_AdminWhitelistAcceptsSingleIP(t *testing.T) {
	db := setupSettingsTestDB(t)
	handler := handlers.NewSettingsHandler(db)
	router := newAdminRouter()
	router.POST("/settings", handler.UpdateSetting)

	body, err := json.Marshal(map[string]string{"key": "security.admin_whitelist", "value": singleAdminIP})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, err := http.NewRequest(http.MethodPost, "/settings", bytes.NewBuffer(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var stored models.Setting
	require.NoError(t, db.Where("key = ?", "security.admin_whitelist").First(&stored).Error)
	assert.Equal(t, singleAdminIP, stored.Value)
}

func TestSettingsHandler_UpdateSetting_AdminWhitelistRefusesSlashWithoutPrefix(t *testing.T) {
	w := postAdminWhitelistSetting(t, "foo/24")

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid admin_whitelist")
}

func TestSettingsHandler_PatchConfig_AdminWhitelistAcceptsSingleIP(t *testing.T) {
	db := setupSettingsTestDB(t)
	handler := handlers.NewSettingsHandler(db)
	router := newAdminRouter()
	router.PATCH("/config", handler.PatchConfig)

	body, err := json.Marshal(map[string]any{
		"security": map[string]any{"admin_whitelist": singleAdminIP},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, err := http.NewRequest(http.MethodPatch, "/config", bytes.NewBuffer(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cfg models.SecurityConfig
	require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&cfg).Error)
	assert.Equal(t, singleAdminIP, cfg.AdminWhitelist)
}

func TestSettingsHandler_PatchConfig_AdminWhitelistRefusesSlashWithoutPrefix(t *testing.T) {
	db := setupSettingsTestDB(t)
	handler := handlers.NewSettingsHandler(db)
	router := newAdminRouter()
	router.PATCH("/config", handler.PatchConfig)

	body, err := json.Marshal(map[string]any{
		"security": map[string]any{"admin_whitelist": "foo/24"},
	})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	req, err := http.NewRequest(http.MethodPatch, "/config", bytes.NewBuffer(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid admin_whitelist")
}
