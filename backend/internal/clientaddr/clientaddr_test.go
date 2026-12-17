package clientaddr

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/ratelimit"
)

func newContext(t *testing.T, remote string, headers map[string]string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = remote
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c.Request = req
	return c
}

func TestRelayedRequestFrom_AbsentByDefault(t *testing.T) {
	c := newContext(t, "192.0.2.1:5000", nil)
	_, ok := RelayedRequestFrom(c)
	assert.False(t, ok)
}

func TestMarkUnknownClient_ReplacesAddressAndRecordsPeer(t *testing.T) {
	c := newContext(t, "127.0.0.1:5000", map[string]string{
		"X-Forwarded-For": "198.51.100.4",
		"X-Real-IP":       "198.51.100.4",
	})

	MarkUnknownClient(c, "127.0.0.1")

	rec, ok := RelayedRequestFrom(c)
	require.True(t, ok)
	assert.Equal(t, "127.0.0.1", rec.Peer)
	assert.Equal(t, "0.0.0.0:0", c.Request.RemoteAddr)
	assert.Empty(t, c.Request.Header.Get("X-Forwarded-For"))
	assert.Empty(t, c.Request.Header.Get("X-Real-IP"))
	assert.Equal(t, "0.0.0.0", c.ClientIP())
}

func TestThrottleKey_DirectClientUsesClientIP(t *testing.T) {
	c := newContext(t, "192.0.2.9:5000", nil)
	assert.Equal(t, "192.0.2.9", ThrottleKey(c))
}

func TestThrottleKey_DirectIPv6UsesPrefix(t *testing.T) {
	c := newContext(t, "[2001:db8:1:2:3:4:5:6]:5000", nil)
	assert.Equal(t, ratelimit.ClientKey("2001:db8:1:2:3:4:5:6"), ThrottleKey(c))
}

func TestThrottleKey_RelayedRequestIsKeyedByPeer(t *testing.T) {
	c := newContext(t, "127.0.0.1:5000", nil)
	MarkUnknownClient(c, "172.17.0.1")

	key := ThrottleKey(c)
	assert.Equal(t, "relayed:172.17.0.1", key)
	assert.NotEqual(t, ThrottleKey(newContext(t, "172.17.0.1:5000", nil)), key)
}

func TestThrottleKey_RelayedIPv6PeerUsesPrefix(t *testing.T) {
	c := newContext(t, "127.0.0.1:5000", nil)
	MarkUnknownClient(c, "2001:db8:1:2:3:4:5:6")

	assert.Equal(t, "relayed:"+ratelimit.ClientKey("2001:db8:1:2:3:4:5:6"), ThrottleKey(c))
}

func TestAuditAddr_RelayedRequestRecordsPeer(t *testing.T) {
	c := newContext(t, "127.0.0.1:5000", nil)
	MarkUnknownClient(c, "172.17.0.1")
	assert.Equal(t, "172.17.0.1", AuditAddr(c))
}

func TestAuditAddr_DirectRequestRecordsClientIP(t *testing.T) {
	c := newContext(t, "192.0.2.9:5000", nil)
	assert.Equal(t, "192.0.2.9", AuditAddr(c))
}
