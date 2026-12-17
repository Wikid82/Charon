package cerberus

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
)

// setAdminCredential signs the request in as admin user 1 with the given credential kind.
func setAdminCredential(kind middleware.CredentialKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		middleware.SetCaller(c, 1, string(models.RoleAdmin))
		middleware.SetCallerCredential(c, kind)
		c.Next()
	}
}

func TestCerberusRateLimitMiddleware_AdminSessionExemptOnControlPlane(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 60, 1), nil)
	r := newLimitedRouter(cerb, []gin.HandlerFunc{setAdminCredential(middleware.CredentialSession)}, "/api/v1/security/status")
	for i := 0; i < 3; i++ {
		assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/security/status", "10.0.0.1:1234", nil).Code)
	}
}

// An automation key for an admin must not bypass the API limiter on the control plane: it stays under its own
// api_key budget as well.
func TestCerberusRateLimitMiddleware_AdminAPIKeyLimitedOnControlPlane(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 60, 1), nil)
	r := newLimitedRouter(cerb, []gin.HandlerFunc{setAdminCredential(middleware.CredentialAPIKey)}, "/api/v1/security/status")

	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/security/status", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodGet, "/api/v1/security/status", "10.0.0.1:1234", nil).Code)
}

func TestCerberusRateLimitMiddleware_UnsetCredentialIsNotExempt(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 60, 1), nil)
	r := newLimitedRouter(cerb, []gin.HandlerFunc{setAdminCredential("")}, "/api/v1/settings")

	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/settings", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodGet, "/api/v1/settings", "10.0.0.1:1234", nil).Code)
}
