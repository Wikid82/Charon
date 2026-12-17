package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// loopbackRemote is the connection address of every request in these tests, a same-machine proxy.
const loopbackRemote = "127.0.0.1:4321"

// bucketStatus sends one POST from loopback through the relay marker middleware, with or without the marker.
func bucketStatus(r http.Handler, relayed bool) int {
	req := httptest.NewRequest(http.MethodPost, "/x", http.NoBody)
	req.RemoteAddr = loopbackRemote
	if relayed {
		req.Header.Set(selfhop.HeaderRelayed, "test-instance")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

// spendBudget repeats send until it answers 429, failing the test when the budget is never spent.
func spendBudget(t *testing.T, send func() int) {
	t.Helper()
	for i := 0; i < 1000; i++ {
		if send() == http.StatusTooManyRequests {
			return
		}
	}
	require.FailNow(t, "budget was never exhausted")
}

// The relayed loopback bucket and the direct loopback bucket are separate: exhausting the first leaves the second
// untouched. Each limiter is driven through the relay marker middleware, as the API chain runs it.
func TestRelayedBucket_IsolatedFromDirectLoopback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("auth limiter", func(t *testing.T) {
		limiter, err := NewAuthRateLimiter(config.AuthRateLimitConfig{}, nil)
		require.NoError(t, err)
		r := gin.New()
		r.Use(RelayedUnknownClient())
		r.POST("/x", limiter.Limit(AuthRateLimitLogin), func(c *gin.Context) { c.Status(http.StatusOK) })

		spendBudget(t, func() int { return bucketStatus(r, true) })
		assert.Equal(t, http.StatusOK, bucketStatus(r, false))
	})

	t.Run("emergency reset throttle", func(t *testing.T) {
		throttle := NewEmergencyResetThrottle("test", nil)
		r := gin.New()
		r.Use(RelayedUnknownClient())
		// A wrong token is the failure the budget counts, so every attempt answers 401.
		r.POST("/x", throttle.Middleware(), func(c *gin.Context) { c.Status(http.StatusUnauthorized) })

		spendBudget(t, func() int { return bucketStatus(r, true) })
		assert.Equal(t, http.StatusUnauthorized, bucketStatus(r, false))
	})
}
