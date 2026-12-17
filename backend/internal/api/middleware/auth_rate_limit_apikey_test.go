package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
)

// newAPIKeyLimiterContext returns a request context from the test peer, with the recorder it writes to.
func newAPIKeyLimiterContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/proxy-hosts", http.NoBody)
	c.Request.RemoteAddr = peerA
	return c, w
}

func TestAuthRateLimiter_StatusReportsAPIKeyBudget(t *testing.T) {
	lim, err := NewAuthRateLimiter(config.AuthRateLimitConfig{ScriptRequests: 42, ScriptWindowSec: 90}, nil)
	require.NoError(t, err)

	assert.Equal(t, AuthRateLimitBudget{Requests: 42, WindowSeconds: 90}, lim.Status().APIKey)
}

func TestAuthRateLimiter_AllowAPIKeyBudgetIsPerUser(t *testing.T) {
	lim, err := NewAuthRateLimiter(config.AuthRateLimitConfig{ScriptRequests: 1, ScriptWindowSec: 60}, nil)
	require.NoError(t, err)

	c, _ := newAPIKeyLimiterContext(t)
	assert.True(t, lim.AllowAPIKey(c, "1"))

	denied, w := newAPIKeyLimiterContext(t)
	assert.False(t, lim.AllowAPIKey(denied, "1"))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)

	other, _ := newAPIKeyLimiterContext(t)
	assert.True(t, lim.AllowAPIKey(other, "2"), "another user's key has its own budget")
}

func TestAuthRateLimiter_AllowAPIKeyDisabledPasses(t *testing.T) {
	lim, err := NewAuthRateLimiter(config.AuthRateLimitConfig{Disabled: true, ScriptRequests: 1, ScriptWindowSec: 60}, nil)
	require.NoError(t, err)

	for range 3 {
		c, _ := newAPIKeyLimiterContext(t)
		assert.True(t, lim.AllowAPIKey(c, "9"))
	}
}

func TestAuthRateLimiter_LookupCheckPeeksThenChargesLoginBudget(t *testing.T) {
	lim, err := NewAuthRateLimiter(config.AuthRateLimitConfig{LoginRequests: 1, LoginWindowSec: 600}, nil)
	require.NoError(t, err)

	// Peeking never consumes, so a client with budget left can be checked any number of times.
	for range 3 {
		c, _ := newAPIKeyLimiterContext(t)
		require.True(t, lim.apiKeyLookupAllowed(c))
	}

	// A failed key is charged once; the next check answers 429 before any lookup.
	c, _ := newAPIKeyLimiterContext(t)
	require.True(t, lim.allow(c, AuthRateLimitLogin))
	denied, w := newAPIKeyLimiterContext(t)
	assert.False(t, lim.apiKeyLookupAllowed(denied))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestAuthRateLimiter_LookupCheckSkipsWhenDisabled(t *testing.T) {
	lim, err := NewAuthRateLimiter(config.AuthRateLimitConfig{Disabled: true, LoginRequests: 1, LoginWindowSec: 600}, nil)
	require.NoError(t, err)

	for range 3 {
		c, _ := newAPIKeyLimiterContext(t)
		assert.True(t, lim.apiKeyLookupAllowed(c))
	}
}
