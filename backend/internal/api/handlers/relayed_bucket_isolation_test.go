package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
	"github.com/styxworks/charon/backend/internal/services"
)

// bucketContext returns a request context from loopback, relayed or direct, with the throttle key the route derives.
func bucketContext(relayed bool) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	c.Request.RemoteAddr = "127.0.0.1:4321"
	if relayed {
		clientaddr.MarkUnknownClient(c, "127.0.0.1")
	}
	return c
}

// Setup, WebSocket upgrade and connection-test budgets are keyed by ThrottleKey, so a relayed loopback caller that
// spends its budget on one surface does not spend the direct loopback caller's budget on it.
func TestRelayedBucket_SetupWebSocketAndConnectionTestAreIsolated(t *testing.T) {
	t.Run("setup", func(t *testing.T) {
		db := OpenTestDB(t)
		require.NoError(t, db.AutoMigrate(&models.User{}))
		h := NewUserHandler(db, nil)
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(middleware.RelayedUnknownClient())
		r.POST("/setup", h.Setup)

		body := []byte(`{"name":"Admin","email":"admin@example.com","password":"long-enough-password","setup_code":"wrong"}`)
		send := func(relayed bool) int {
			req := httptest.NewRequest(http.MethodPost, "/setup", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "127.0.0.1:4321"
			if relayed {
				req.Header.Set(selfhop.HeaderRelayed, "test-instance")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			return w.Code
		}
		for range 1000 {
			if send(true) == http.StatusTooManyRequests {
				break
			}
		}
		assert.Equal(t, http.StatusTooManyRequests, send(true), "the relayed setup budget is spent")
		assert.Equal(t, http.StatusForbidden, send(false), "the direct setup budget is untouched; the wrong code is refused")
	})

	t.Run("websocket upgrade", func(t *testing.T) {
		quota := services.NewStreamQuota(1, 10)
		acquire := func(relayed bool) bool {
			release, ok := quota.Acquire(streamQuotaKey(bucketContext(relayed)))
			if ok {
				release()
			}
			return ok
		}
		// Hold the relayed slot so the second relayed attempt is refused while the direct slot is still free.
		release, ok := quota.Acquire(streamQuotaKey(bucketContext(true)))
		require.True(t, ok)
		defer release()
		assert.False(t, acquire(true), "the relayed per-caller slot is taken")
		assert.True(t, acquire(false), "the direct per-caller slot is untouched")
	})

	t.Run("connection test", func(t *testing.T) {
		rate, burst := ratelimit.PerWindow(1, time.Minute)
		gate := &connectionTestGate{limiter: ratelimit.MustNewKeyedLimiter(ratelimit.Config{Rate: rate, Burst: burst})}
		assert.True(t, gate.allowConnectionTest(bucketContext(true)))
		assert.False(t, gate.allowConnectionTest(bucketContext(true)), "the relayed budget is spent")
		assert.True(t, gate.allowConnectionTest(bucketContext(false)), "the direct budget is untouched")
	})
}
