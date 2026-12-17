package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

func TestAuthHandler_Me_ReportsAuthMethod(t *testing.T) {
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.User{}))
	u := &models.User{UUID: uuid.NewString(), Email: uuid.NewString() + "@example.com", Role: models.RoleAdmin, Enabled: true}
	require.NoError(t, u.SetPassword("correct-password"))
	require.NoError(t, db.Create(u).Error)
	h := NewAuthHandlerWithDB(services.NewAuthService(db, config.Config{JWTSecret: "test-secret"}), db, nil)

	for kind, want := range map[middleware.CredentialKind]string{
		middleware.CredentialSession: "session",
		middleware.CredentialAPIKey:  "api_key",
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", http.NoBody)
		middleware.SetCaller(c, u.ID, string(u.Role))
		middleware.SetCallerCredential(c, kind)

		h.Me(c)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), `"auth_method":"`+want+`"`)
	}
}
