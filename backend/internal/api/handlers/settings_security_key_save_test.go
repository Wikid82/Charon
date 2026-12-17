package handlers

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil/gormfault"
)

// securitySettingsHandler returns a settings handler over a database with a default security config, a proxy that
// accepts every apply and a counting Cerberus cache.
func securitySettingsHandler(t *testing.T) (*SettingsHandler, *gorm.DB, *countingCaddyManager, *countingInvalidator) {
	t.Helper()
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityConfig{}))
	require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, AdminWhitelist: "192.168.0.0/16"}).Error)
	mgr := &countingCaddyManager{}
	cache := &countingInvalidator{}
	h := NewSettingsHandlerWithDeps(db, mgr, nil, nil, "")
	h.Cerberus = cache
	return h, db, mgr, cache
}

func TestSecuritySettingSaveDropsCerberusCacheAndApplies(t *testing.T) {
	h, db, mgr, cache := securitySettingsHandler(t)

	code, body := postSetting(h, `{"key":"security.note","value":"x"}`)

	require.Equal(t, http.StatusOK, code, body)
	assert.GreaterOrEqual(t, cache.calls, 1, "a stored security setting drops the Cerberus cache")
	assert.Equal(t, 1, mgr.calls, "a stored security setting applies the proxy once")
	value, found := storedSettingValue(t, db, "security.note")
	require.True(t, found)
	assert.Equal(t, "x", value)
}

func TestSecuritySettingStoreFailureAnswersServerErrorWithoutApply(t *testing.T) {
	h, db, mgr, _ := securitySettingsHandler(t)
	failSettingWritesFor(db, "security.note")

	code, body := postSetting(h, `{"key":"security.note","value":"x"}`)

	require.Equal(t, http.StatusInternalServerError, code, body)
	assert.Contains(t, body, "Failed to save setting")
	assert.Zero(t, mgr.calls, "a setting that was not stored applies nothing")
	_, found := storedSettingValue(t, db, "security.note")
	assert.False(t, found)
}

func TestAdminWhitelistDefaultRowFailureAnswersServerErrorAndKeepsBoth(t *testing.T) {
	h, db, mgr, _ := securitySettingsHandler(t)
	gormfault.Inject(t, db, gormfault.Update, "security_configs", nil)

	code, body := postSetting(h, `{"key":"security.admin_whitelist","value":"10.0.0.0/8"}`)

	require.Equal(t, http.StatusInternalServerError, code, body)
	assert.Contains(t, body, "Failed to update security config")
	assert.Zero(t, mgr.calls, "a failed write applies nothing")
	var stored models.SecurityConfig
	require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&stored).Error)
	assert.Equal(t, "192.168.0.0/16", stored.AdminWhitelist, "the default row keeps its allow-list")
	_, found := storedSettingValue(t, db, "security.admin_whitelist")
	assert.False(t, found, "the setting write is undone with the transaction")
}
