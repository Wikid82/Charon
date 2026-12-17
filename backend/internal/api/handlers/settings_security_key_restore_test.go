package handlers

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
)

// refusingSettingsHandler returns a settings handler over a database with a default security config whose proxy apply
// is refused.
func refusingSettingsHandler(t *testing.T) (*SettingsHandler, *gorm.DB) {
	t.Helper()
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityConfig{}))
	require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, AdminWhitelist: "192.168.0.0/16"}).Error)
	refuse := &countingCaddyManager{applyErr: fmt.Errorf("caddy refused the config")}
	return NewSettingsHandlerWithDeps(db, refuse, nil, nil, ""), db
}

func postSetting(h *SettingsHandler, body string) (code int, respBody string) {
	c, w := proxyApplyAdminContext(http.MethodPost, "/settings", []byte(body), context.Background())
	h.UpdateSetting(c)
	return w.Code, w.Body.String()
}

func TestSecuritySettingRefusedByProxyIsRemoved(t *testing.T) {
	h, db := refusingSettingsHandler(t)

	code, body := postSetting(h, `{"key":"security.note","value":"x"}`)

	require.Equal(t, http.StatusInternalServerError, code, body)
	assert.Contains(t, body, msgModuleApplyFailed)
	var count int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", "security.note").Count(&count).Error)
	assert.Zero(t, count, "a setting the proxy refuses did not exist before the request, so it is removed")
}

func TestAdminWhitelistRefusedByProxyIsPutBack(t *testing.T) {
	h, db := refusingSettingsHandler(t)

	code, body := postSetting(h, `{"key":"security.admin_whitelist","value":"10.0.0.0/8"}`)

	require.Equal(t, http.StatusInternalServerError, code, body)
	assert.Contains(t, body, msgModuleApplyFailed)
	var stored models.SecurityConfig
	require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&stored).Error)
	assert.Equal(t, "192.168.0.0/16", stored.AdminWhitelist, "the default row's allow-list comes back")
	var count int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", "security.admin_whitelist").Count(&count).Error)
	assert.Zero(t, count, "the setting written for the request is removed again")
}

func TestRollbackFailedSwitchApplyReappliesOnce(t *testing.T) {
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.SecurityConfig{}))
	rollbackErr := fmt.Errorf("apply failed: %w, %w", errRefused, caddy.ErrRollbackFailed)
	applier := &scriptedApply{errs: []error{rollbackErr, nil}}
	h := NewSettingsHandlerWithDeps(db, applier, nil, nil, "")

	code, body := postSetting(h, `{"key":"security.waf.enabled","value":"true"}`)

	require.Equal(t, http.StatusInternalServerError, code, body)
	assert.Contains(t, body, msgModuleApplyFailed)
	assert.Len(t, applier.seen, 2, "one best-effort re-apply after the restore when Caddy's rollback failed")
}
