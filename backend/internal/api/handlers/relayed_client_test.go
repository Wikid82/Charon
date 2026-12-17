package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// relayedTestInstance is the relay marker value of the proxy under test.
const relayedTestInstance = selfhop.InstanceID("handlers-relay-test")

// newRelayedRouter mounts the hop middleware in front of handler, as the server does.
func newRelayedRouter(t *testing.T, handler gin.HandlerFunc) *gin.Engine {
	t.Helper()
	secret, err := selfhop.NewSecret()
	require.NoError(t, err)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(nil))
	r.Use(middleware.SelfHop(secret, relayedTestInstance, security.TrustedProxyMatcher{}))
	r.GET("/probe", handler)
	return r
}

// A request that Charon's proxy relayed without a verified proof has no address
// to report, so my-ip says the source is unknown and gives no address.
func TestGetMyIP_RelayedRequestReportsUnknownSource(t *testing.T) {
	r := newRelayedRouter(t, NewSystemHandler().GetMyIP)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	req.RemoteAddr = "127.0.0.1:4444"
	req.Header.Set(selfhop.HeaderRelayed, string(relayedTestInstance))
	req.Header.Set("X-Forwarded-For", "198.51.100.4")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var resp MyIPResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, MyIPResponse{IP: "", Source: MyIPSourceUnknown}, resp)
	assert.Contains(t, w.Body.String(), `"source":"unknown"`)
}

// The audit actor for a relayed request is the delivering peer, never the
// address the request claims.
func TestAuditActor_RelayedRequestRecordsDeliveringPeer(t *testing.T) {
	r := newRelayedRouter(t, func(c *gin.Context) {
		c.String(http.StatusOK, auditActor(c))
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	req.RemoteAddr = "127.0.0.1:4444"
	req.Header.Set(selfhop.HeaderRelayed, "")
	req.Header.Set("X-Forwarded-For", "198.51.100.4")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "127.0.0.1", w.Body.String())
}
