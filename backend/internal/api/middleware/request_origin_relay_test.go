package middleware

import (
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/clientaddr"
	"github.com/styxworks/charon/backend/internal/ratelimit"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// testInstanceID is the instance ID of the proxy under test.
const testInstanceID = selfhop.InstanceID("instance-under-test")

// relayProbe records what a handler behind the hop middleware sees.
type relayProbe struct {
	clientIP   string
	remoteAddr string
	throttle   string
	audit      string
	relayed    bool
	peer       string
	hasMarker  bool
	xff        string
	hasOrigin  bool
}

func relayRouter(t *testing.T, secret *selfhop.Secret, configured []string, res *relayProbe) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(configured))
	r.Use(selfHopHandler(secret, testInstanceID, security.NewTrustedProxyMatcher(configured), localPeers, ratelimit.NewWarnBudget(3, time.Minute, nil)))
	r.GET("/probe", func(c *gin.Context) {
		res.clientIP = c.ClientIP()
		res.remoteAddr = c.Request.RemoteAddr
		res.throttle = clientaddr.ThrottleKey(c)
		res.audit = clientaddr.AuditAddr(c)
		record, relayed := clientaddr.RelayedRequestFrom(c)
		res.relayed, res.peer = relayed, record.Peer
		_, res.hasMarker = c.Request.Header[http.CanonicalHeaderKey(selfhop.HeaderRelayed)]
		res.xff = c.Request.Header.Get("X-Forwarded-For")
		_, res.hasOrigin = RequestOriginFrom(c)
		c.Status(http.StatusNoContent)
	})
	return r
}

func TestRelay_MarkerWithoutProofFromLoopbackIsUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), nil, &res)

	doProbe(r, "127.0.0.1:5555", map[string]string{
		selfhop.HeaderRelayed: string(testInstanceID),
		"X-Forwarded-For":     "198.51.100.4",
	})

	assert.Equal(t, "0.0.0.0", res.clientIP)
	assert.Equal(t, "0.0.0.0:0", res.remoteAddr)
	assert.True(t, res.relayed)
	assert.Equal(t, "127.0.0.1", res.peer)
	assert.Equal(t, "relayed:127.0.0.1", res.throttle)
	assert.Equal(t, "127.0.0.1", res.audit)
	assert.Empty(t, res.xff)
	assert.False(t, res.hasMarker, "the marker never reaches a handler")
	assert.False(t, res.hasOrigin)
}

func TestRelay_MarkerValueDoesNotMatter(t *testing.T) {
	for _, value := range []string{"", "x", "another-instance"} {
		var res relayProbe
		r := relayRouter(t, newOriginSecret(t), nil, &res)
		doProbe(r, "127.0.0.1:5555", map[string]string{selfhop.HeaderRelayed: value})
		assert.True(t, res.relayed, "value %q", value)
		assert.Equal(t, "0.0.0.0", res.clientIP, "value %q", value)
	}
}

func TestRelay_MarkerFromGatewayPeerIsUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), nil, &res)

	doProbe(r, "172.17.0.1:5555", map[string]string{selfhop.HeaderRelayed: string(testInstanceID)})

	assert.True(t, res.relayed)
	assert.Equal(t, "172.17.0.1", res.peer)
	assert.Equal(t, "0.0.0.0", res.clientIP)
}

func TestRelay_VerifiedProofWinsOverMarker(t *testing.T) {
	secret := newOriginSecret(t)
	var res relayProbe
	r := relayRouter(t, secret, nil, &res)

	doProbe(r, "127.0.0.1:5555", map[string]string{
		selfhop.HeaderSecret:  secret.Reveal(),
		selfhop.HeaderClient:  "198.51.100.8",
		selfhop.HeaderRelayed: string(testInstanceID),
	})

	assert.True(t, res.hasOrigin)
	assert.False(t, res.relayed)
	assert.Equal(t, "198.51.100.8", res.clientIP)
	assert.Equal(t, "198.51.100.8", res.throttle)
}

func TestRelay_WrongSecretWithMarkerIsUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), nil, &res)

	doProbe(r, "127.0.0.1:5555", map[string]string{
		selfhop.HeaderSecret:  "not-the-secret-value-0000000000000000",
		selfhop.HeaderClient:  "198.51.100.8",
		selfhop.HeaderRelayed: string(testInstanceID),
	})

	assert.True(t, res.relayed)
	assert.Equal(t, "0.0.0.0", res.clientIP)
	assert.False(t, res.hasOrigin)
}

func TestRelay_ValidSecretFromNonLocalPeerWithMarkerIsUnknownClient(t *testing.T) {
	secret := newOriginSecret(t)
	var res relayProbe
	r := relayRouter(t, secret, nil, &res)

	doProbe(r, "203.0.113.5:5555", map[string]string{
		selfhop.HeaderSecret:  secret.Reveal(),
		selfhop.HeaderClient:  "198.51.100.8",
		selfhop.HeaderRelayed: string(testInstanceID),
	})

	assert.True(t, res.relayed)
	assert.Equal(t, "203.0.113.5", res.peer)
	assert.Equal(t, "0.0.0.0", res.clientIP)
	assert.False(t, res.hasOrigin)
}

func TestRelay_TrustedPeerWithOwnMarkerIsUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), []string{"192.0.2.10/32"}, &res)

	doProbe(r, "192.0.2.10:5555", map[string]string{
		selfhop.HeaderRelayed: string(testInstanceID),
		"X-Forwarded-For":     "198.51.100.4",
	})

	assert.True(t, res.relayed)
	assert.Equal(t, "192.0.2.10", res.peer)
	assert.Equal(t, "0.0.0.0", res.clientIP)
}

func TestRelay_TrustedPeerWithOtherMarkerUsesChain(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), []string{"192.0.2.10/32"}, &res)

	doProbe(r, "192.0.2.10:5555", map[string]string{
		selfhop.HeaderRelayed: "other-proxy",
		"X-Forwarded-For":     "198.51.100.4",
	})

	assert.False(t, res.relayed)
	assert.Equal(t, "198.51.100.4", res.clientIP)
	assert.Equal(t, "198.51.100.4", res.throttle)
	assert.Equal(t, "198.51.100.4", res.audit)
}

func TestRelay_TrustedPeerWithOtherMarkerAndOwnChainIsUnknownClient(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), []string{"192.0.2.10/32"}, &res)

	doProbe(r, "192.0.2.10:5555", map[string]string{
		selfhop.HeaderRelayed: "other-proxy",
		"X-Forwarded-For":     "172.18.0.5",
	})

	assert.True(t, res.relayed)
	assert.Equal(t, "0.0.0.0", res.clientIP)
}

func TestRelay_NoMarkerChangesNothing(t *testing.T) {
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), nil, &res)

	doProbe(r, "127.0.0.1:5555", map[string]string{"X-Forwarded-For": "198.51.100.4"})

	assert.False(t, res.relayed)
	assert.Equal(t, "127.0.0.1:5555", res.remoteAddr)
}

func TestRelay_MarkerWithoutProofLogsWarningOnce(t *testing.T) {
	buf := captureLogs(t)
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), nil, &res)

	doProbe(r, "127.0.0.1:5555", map[string]string{selfhop.HeaderRelayed: "x"})

	assert.Contains(t, buf.String(), "treated as an unknown client")
	assert.NotContains(t, buf.String(), "Ignored unverified forwarding proof")
}

func TestRelay_MarkerOnlyDoesNotLogProofWarning(t *testing.T) {
	buf := captureLogs(t)
	var res relayProbe
	r := relayRouter(t, newOriginSecret(t), []string{"192.0.2.10/32"}, &res)

	doProbe(r, "192.0.2.10:5555", map[string]string{selfhop.HeaderRelayed: "other-proxy"})

	assert.NotContains(t, buf.String(), "Ignored unverified forwarding proof")
}
