package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

func relayedUnknownRouter(res *relayProbe) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RelayedUnknownClient())
	r.GET("/probe", func(c *gin.Context) {
		res.clientIP = c.ClientIP()
		record, relayed := clientaddr.RelayedRequestFrom(c)
		res.relayed, res.peer = relayed, record.Peer
		_, res.hasMarker = c.Request.Header[http.CanonicalHeaderKey(selfhop.HeaderRelayed)]
		c.Status(http.StatusNoContent)
	})
	return r
}

func TestRelayedUnknownClient_MarkerMakesUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayedUnknownRouter(&res)

	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	req.RemoteAddr = "127.0.0.1:5555"
	req.Header.Set(selfhop.HeaderRelayed, "")
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.True(t, res.relayed)
	assert.Equal(t, "127.0.0.1", res.peer)
	assert.Equal(t, "0.0.0.0", res.clientIP)
	assert.False(t, res.hasMarker)
}

func TestRelayedUnknownClient_NoMarkerChangesNothing(t *testing.T) {
	var res relayProbe
	r := relayedUnknownRouter(&res)

	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	req.RemoteAddr = "127.0.0.1:5555"
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.False(t, res.relayed)
	assert.Equal(t, "127.0.0.1", res.clientIP)
}

func TestRelayedUnknownClient_UnparsablePeerUsesRawValue(t *testing.T) {
	var res relayProbe
	r := relayedUnknownRouter(&res)

	req := httptest.NewRequest(http.MethodGet, "/probe", http.NoBody)
	req.RemoteAddr = "no-port-here"
	req.Header.Set(selfhop.HeaderRelayed, "x")
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.True(t, res.relayed)
	assert.Equal(t, "no-port-here", res.peer)
}
