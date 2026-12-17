package cerberus

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// The relayed loopback bucket of the API limiter is separate from the direct loopback bucket: a relayed request that
// spends the budget does not make the direct request from the same machine answer 429.
func TestRateLimitMiddleware_RelayedBucketIsIsolatedFromDirectLoopback(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 60, 1), nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RelayedUnknownClient(), cerb.RateLimitMiddleware())
	r.GET("/api/v1/settings", func(c *gin.Context) { c.Status(http.StatusOK) })

	relayed := map[string]string{selfhop.HeaderRelayed: "test-instance"}
	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/settings", "127.0.0.1:4321", relayed).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodGet, "/api/v1/settings", "127.0.0.1:4321", relayed).Code)
	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/settings", "127.0.0.1:4321", nil).Code)
}
