package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/ratelimit"
	"github.com/Wikid82/charon/backend/internal/services"
	"github.com/Wikid82/charon/backend/internal/testutil"
)

func profileRouter(t *testing.T, guard PasswordAttemptGuard) (*gin.Engine, *gorm.DB, *models.User) {
	t.Helper()
	handler, db := setupUserHandler(t)
	// Set unconditionally: a nil guard here replaces the default test guard.
	handler.SetPasswordAttemptGuard(guard)
	user := &models.User{UUID: uuid.NewString(), Email: "guard@example.com", Name: "Guard", APIKey: uuid.NewString()}
	require.NoError(t, user.SetPassword("password123"))
	require.NoError(t, db.Create(user).Error)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("userID", user.ID)
		c.Next()
	})
	r.POST("/profile", handler.UpdateProfile)
	return r, db, user
}

func postJSON(r *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestUserHandler_UpdateProfile_PasswordGuardDeniesEmailChange(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	r, db, user := profileRouter(t, guard)

	w := postJSON(r, "/profile", map[string]string{"name": "Guard", "email": "new@example.com", "current_password": "password123"})
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "60", w.Header().Get("Retry-After"))
	assert.Equal(t, 1, guard.calls)

	var stored models.User
	require.NoError(t, db.First(&stored, user.ID).Error)
	assert.Equal(t, "guard@example.com", stored.Email)
}

func TestUserHandler_UpdateProfile_PasswordGuardOnlyOnPasswordBranch(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	r, _, _ := profileRouter(t, guard)

	w := postJSON(r, "/profile", map[string]string{"name": "Renamed", "email": "guard@example.com"})
	assert.Equal(t, http.StatusOK, w.Code, "a name-only update never verifies a password")

	w = postJSON(r, "/profile", map[string]string{"name": "Renamed", "email": "new@example.com"})
	assert.Equal(t, http.StatusBadRequest, w.Code, "a missing password is rejected before the guard")
	assert.Zero(t, guard.calls)
}

func TestUserHandler_UpdateProfile_PasswordGuardAllows(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	r, _, _ := profileRouter(t, guard)

	w := postJSON(r, "/profile", map[string]string{"name": "Guard", "email": "new@example.com", "current_password": "wrong"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w = postJSON(r, "/profile", map[string]string{"name": "Guard", "email": "new@example.com", "current_password": "password123"})
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 2, guard.calls)
}

func exportRouter(t *testing.T, guard PasswordAttemptGuard) *gin.Engine {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(testutil.MemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.SSLCertificate{}, &models.ProxyHost{}, &models.User{}))
	h := NewCertificateHandler(services.NewCertificateService(t.TempDir(), db, nil), nil, nil)
	user := models.User{UUID: uuid.NewString(), APIKey: uuid.NewString(), Email: "export-guard.com", Role: models.RoleAdmin, Enabled: true}
	require.NoError(t, user.SetPassword("correct-password"))
	require.NoError(t, db.Create(&user).Error)
	h.SetDB(db)
	if guard != nil {
		h.SetPasswordAttemptGuard(guard)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("role", string(user.Role))
		c.Set("userID", user.ID)
		c.Next()
	})
	r.POST("/api/certificates/:uuid/export", h.Export)
	return r
}

func TestCertificateHandler_Export_PasswordGuardDeniesKeyExport(t *testing.T) {
	guard := &fakePasswordGuard{allow: false}
	r := exportRouter(t, guard)

	w := postJSON(r, "/api/certificates/abc/export", map[string]any{"format": "pem", "include_key": true, "password": "x"})
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, 1, guard.calls)

	w = postJSON(r, "/api/certificates/abc/export", map[string]any{"format": "pem", "include_key": false})
	assert.NotEqual(t, http.StatusTooManyRequests, w.Code, "certificate-only export is not charged")
	assert.Equal(t, 1, guard.calls)
}

func TestCertificateHandler_Export_PasswordGuardAllowsThenReauthenticates(t *testing.T) {
	guard := &fakePasswordGuard{allow: true}
	r := exportRouter(t, guard)

	w := postJSON(r, "/api/certificates/abc/export", map[string]any{"format": "pem", "include_key": true, "password": "x"})
	assert.Equal(t, http.StatusForbidden, w.Code, "the existing re-authentication checks still run")
	assert.Contains(t, w.Body.String(), "incorrect password")
	assert.Equal(t, 1, guard.calls)
}

func TestAllowPasswordAttempt_NilGuardRefusesWithoutVerifying(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base, hook := logtest.NewNullLogger()
	unconfiguredGuardWarn = ratelimit.NewWarnBudget(1, time.Minute, time.Now)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("logger", logrus.NewEntry(base))

	assert.False(t, allowPasswordAttempt(nil, c))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.JSONEq(t, `{"error":"Sign-in protection is unavailable"}`, w.Body.String())
	require.Len(t, hook.Entries, 1)
	assert.Equal(t, logrus.ErrorLevel, hook.LastEntry().Level)

	assert.False(t, allowPasswordAttempt(nil, c))
	assert.Len(t, hook.Entries, 1, "the Error line is budgeted")
}

func TestPasswordGuardedHandlers_UnwiredGuardRefusesBeforeVerifying(t *testing.T) {
	t.Run("profile email change", func(t *testing.T) {
		r, db, user := profileRouter(t, nil)
		w := postJSON(r, "/profile", map[string]string{"name": "Guard", "email": "new@example.com", "current_password": "password123"})
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		var stored models.User
		require.NoError(t, db.First(&stored, user.ID).Error)
		assert.Equal(t, "guard@example.com", stored.Email)
	})

	t.Run("certificate key export", func(t *testing.T) {
		r := exportRouter(t, nil)
		w := postJSON(r, "/api/certificates/abc/export", map[string]any{"format": "pem", "include_key": true, "password": "x"})
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("invite accept", func(t *testing.T) {
		db := openInviteHTTPDB(t)
		gin.SetMode(gin.TestMode)
		h := NewUserHandler(db, nil)
		r := gin.New()
		r.POST("/accept", h.AcceptInvite)
		w := postJSON(r, "/accept", map[string]string{"token": "unused-token", "name": "Invitee", "password": "password-1234"})
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})
}
