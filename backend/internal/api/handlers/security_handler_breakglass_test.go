package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/models"
)

const (
	breakGlassCode   = "open-sesame"
	remoteOutsideLAN = "198.51.100.7:5000"
)

// breakGlassHandler returns a handler over a disabled default row that holds a break-glass hash for breakGlassCode.
// A nil guard leaves the handler unwired.
func breakGlassHandler(t *testing.T, guard PasswordAttemptGuard) (h *SecurityHandler, stored func() models.SecurityConfig) {
	t.Helper()
	db := setupTestDB(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(breakGlassCode), bcrypt.MinCost)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, BreakGlassHash: string(hash)}).Error)
	h = NewSecurityHandler(config.SecurityConfig{}, db, nil)
	t.Cleanup(h.Close)
	if guard != nil {
		h.SetPasswordAttemptGuard(guard)
	}
	stored = func() models.SecurityConfig {
		var row models.SecurityConfig
		require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&row).Error)
		return row
	}
	return h, stored
}

func serveSecurityPost(h *SecurityHandler, path string, handler gin.HandlerFunc, remoteAddr, body string) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.POST(path, handler)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func enableWithCode(h *SecurityHandler, code string) *httptest.ResponseRecorder {
	return serveSecurityPost(h, "/security/enable", h.Enable, "192.0.2.10:5000", `{"break_glass_token":"`+code+`"}`)
}

func TestSecurityHandler_Enable_WrongCodeIsCountedAndRefused(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	h, stored := breakGlassHandler(t, guard)

	assert.Equal(t, http.StatusUnauthorized, enableWithCode(h, "nope").Code)
	assert.Equal(t, 1, guard.calls)
	assert.False(t, stored().Enabled)

	denied := &fakePasswordGuard{allow: false}
	h.SetPasswordAttemptGuard(denied)
	w := enableWithCode(h, "nope")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "60", w.Header().Get("Retry-After"))
	assert.Equal(t, 1, denied.calls)
	assert.False(t, stored().Enabled)
}

func TestSecurityHandler_Enable_CorrectCodeEnablesAndIsCounted(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	h, stored := breakGlassHandler(t, guard)

	assert.Equal(t, http.StatusOK, enableWithCode(h, breakGlassCode).Code)
	assert.Equal(t, 1, guard.calls)
	assert.True(t, stored().Enabled)
}

func TestSecurityHandler_Enable_WithoutCodeIsNotCharged(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	h, _ := breakGlassHandler(t, guard)

	w := serveSecurityPost(h, "/security/enable", h.Enable, "192.0.2.10:5000", `{}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "no allow-list and no code")
	assert.Zero(t, guard.calls)
}

func TestSecurityHandler_Enable_UnwiredGuardRefusesBeforeReading(t *testing.T) {
	h, stored := breakGlassHandler(t, nil)

	w := enableWithCode(h, breakGlassCode)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.False(t, stored().Enabled)
}

func TestSecurityHandler_Enable_HashReplacedBeforeLockIsConflict(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	h, stored := breakGlassHandler(t, guard)
	replacement, err := bcrypt.GenerateFromPassword([]byte("rotated-code"), bcrypt.MinCost)
	require.NoError(t, err)
	h.afterBreakGlassRead = func() {
		h.afterBreakGlassRead = nil
		row := stored()
		row.BreakGlassHash = string(replacement)
		require.NoError(t, h.db.Save(&row).Error)
	}

	w := enableWithCode(h, breakGlassCode)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.JSONEq(t, `{"error":"security configuration changed; retry","error_code":"security_config_changed"}`, w.Body.String())
	row := stored()
	assert.False(t, row.Enabled, "nothing is written when the row changed")
	assert.Equal(t, string(replacement), row.BreakGlassHash)
}

func TestSecurityHandler_Disable_NonLocalCodeIsCountedAndRefused(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	h, stored := breakGlassHandler(t, guard)
	require.NoError(t, h.db.Model(&models.SecurityConfig{}).Where("name = ?", models.DefaultSecurityConfigName).Update("enabled", true).Error)

	w := serveDisable(t, h, remoteOutsideLAN, `{"break_glass_token":"nope"}`)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, 1, guard.calls)
	assert.True(t, stored().Enabled)
}

func TestSecurityHandler_Disable_NonLocalWithoutCodeIsNotCharged(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	h, _ := breakGlassHandler(t, guard)

	w := serveDisable(t, h, remoteOutsideLAN, `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Zero(t, guard.calls)
}

func TestSecurityHandler_Disable_CorrectCodeDisablesAndIsCounted(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	h, stored := breakGlassHandler(t, guard)
	require.NoError(t, h.db.Model(&models.SecurityConfig{}).Where("name = ?", models.DefaultSecurityConfigName).Update("enabled", true).Error)

	w := serveDisable(t, h, remoteOutsideLAN, `{"break_glass_token":"`+breakGlassCode+`"}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, guard.calls)
	assert.False(t, stored().Enabled)
}

func TestSecurityHandler_Disable_UnwiredGuardRefuses(t *testing.T) {
	h, _ := breakGlassHandler(t, nil)

	w := serveDisable(t, h, remoteOutsideLAN, `{"break_glass_token":"`+breakGlassCode+`"}`)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestSecurityHandler_Enable_CodeWithoutStoredRowIsCounted(t *testing.T) {
	db := setupTestDB(t)
	h := NewSecurityHandler(config.SecurityConfig{}, db, nil)
	t.Cleanup(h.Close)
	guard := &fakePasswordGuard{allow: true}
	h.SetPasswordAttemptGuard(guard)

	w := enableWithCode(h, breakGlassCode)
	assert.NotEqual(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, 1, guard.calls)
}

func TestSecurityHandler_Enable_CodeWithUnreadableConfigIsServerError(t *testing.T) {
	h, _ := breakGlassHandler(t, &fakePasswordGuard{allow: true})
	require.NoError(t, h.db.Migrator().DropTable(&models.SecurityConfig{}))

	w := enableWithCode(h, breakGlassCode)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.JSONEq(t, `{"error":"failed to read config"}`, w.Body.String())
}
