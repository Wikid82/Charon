package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// changePasswordRouter serves ChangePassword for userID (0 leaves the caller unset).
func changePasswordRouter(handler *AuthHandler, userID uint) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if userID != 0 {
			c.Set("userID", userID)
		}
		c.Next()
	})
	r.POST("/change-password", handler.ChangePassword)
	return r
}

func changePasswordBody(r *gin.Engine, oldPassword string) *httptest.ResponseRecorder {
	payload, _ := json.Marshal(map[string]string{"old_password": oldPassword, "new_password": "newpassword123"})
	req := httptest.NewRequest(http.MethodPost, "/change-password", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func seedChangePasswordUser(t *testing.T, db *gorm.DB) *models.User {
	t.Helper()
	user := &models.User{UUID: uuid.NewString(), Email: "cp@example.com", Name: "Change"}
	require.NoError(t, user.SetPassword("oldpassword"))
	require.NoError(t, db.Create(user).Error)
	return user
}

func TestAuthHandler_ChangePassword_GuardDenialStopsBeforeVerifying(t *testing.T) {
	handler, db := setupAuthHandler(t)
	user := seedChangePasswordUser(t, db)
	guard := &fakePasswordGuard{allow: false}
	handler.SetPasswordAttemptGuard(guard)

	w := changePasswordBody(changePasswordRouter(handler, user.ID), "oldpassword")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, 1, guard.calls)

	var stored models.User
	require.NoError(t, db.First(&stored, user.ID).Error)
	assert.True(t, stored.CheckPassword("oldpassword"), "a refused attempt changes nothing")
}

func TestAuthHandler_ChangePassword_GuardChargedOncePerAttempt(t *testing.T) {
	handler, db := setupAuthHandler(t)
	user := seedChangePasswordUser(t, db)
	guard := &fakePasswordGuard{allow: true}
	handler.SetPasswordAttemptGuard(guard)
	r := changePasswordRouter(handler, user.ID)

	assert.Equal(t, http.StatusBadRequest, changePasswordBody(r, "wrong").Code)
	assert.Equal(t, http.StatusOK, changePasswordBody(r, "oldpassword").Code)
	assert.Equal(t, 2, guard.calls)
}

func TestAuthHandler_ChangePassword_UnwiredGuardRefuses(t *testing.T) {
	handler, db := setupAuthHandler(t)
	user := seedChangePasswordUser(t, db)
	handler.SetPasswordAttemptGuard(nil)

	w := changePasswordBody(changePasswordRouter(handler, user.ID), "oldpassword")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.JSONEq(t, `{"error":"Sign-in protection is unavailable"}`, w.Body.String())
}

func TestAuthHandler_ChangePassword_FixedFailureMessages(t *testing.T) {
	t.Run("wrong current password", func(t *testing.T) {
		handler, db := setupAuthHandler(t)
		user := seedChangePasswordUser(t, db)
		handler.SetPasswordAttemptGuard(allowAllPasswordGuard{})

		w := changePasswordBody(changePasswordRouter(handler, user.ID), "wrong")
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.JSONEq(t, `{"error":"Current password is incorrect"}`, w.Body.String())
	})

	t.Run("account missing", func(t *testing.T) {
		handler, _ := setupAuthHandler(t)
		handler.SetPasswordAttemptGuard(allowAllPasswordGuard{})

		w := changePasswordBody(changePasswordRouter(handler, 4242), "oldpassword")
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, `{"error":"User not found"}`, w.Body.String())
	})

	t.Run("internal failure hides detail", func(t *testing.T) {
		handler, db := setupAuthHandler(t)
		user := seedChangePasswordUser(t, db)
		require.NoError(t, db.Migrator().DropTable(&models.User{}))
		handler.SetPasswordAttemptGuard(allowAllPasswordGuard{})

		w := changePasswordBody(changePasswordRouter(handler, user.ID), "oldpassword")
		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.JSONEq(t, `{"error":"Failed to change password"}`, w.Body.String())
	})
}

func TestAuthHandler_ChangePassword_ServiceSentinelsAreMatchable(t *testing.T) {
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.Setting{}))
	svc := services.NewAuthService(db, config.Config{JWTSecret: "test-secret"})
	assert.ErrorIs(t, svc.ChangePassword(999, "x", "y"), services.ErrUserNotFound)
}
