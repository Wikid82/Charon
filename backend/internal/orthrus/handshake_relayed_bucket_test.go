package orthrus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/clientaddr"
)

// handshakeKeyFor returns the throttle key the handshake route derives for a request from loopback, relayed or direct.
func handshakeKeyFor(relayed bool) string {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	c.Request.RemoteAddr = "127.0.0.1:4321"
	if relayed {
		clientaddr.MarkUnknownClient(c, "127.0.0.1")
	}
	return clientaddr.ThrottleKey(c)
}

// Exhausting the failure budget of a relayed loopback client leaves the direct loopback client's budget untouched.
func TestHandshake_RelayedBucketIsIsolatedFromDirectLoopback(t *testing.T) {
	f := newHandshakeFixture(t)
	f.addAgent(hsUUIDA, "agent-a", hsKeyA)
	relayed := handshakeKeyFor(true)
	direct := handshakeKeyFor(false)
	require.NotEqual(t, relayed, direct)

	for i := 0; i < handshakeFailuresPerWindow; i++ {
		_, rej := f.srv.authenticate(context.Background(), relayed, hsUUIDA, hsWrongKey)
		require.NotNil(t, rej)
		require.Equal(t, http.StatusUnauthorized, rej.status)
	}
	agent, rej := f.srv.authenticate(context.Background(), relayed, hsUUIDA, hsKeyA)
	assert.Nil(t, agent)
	require.NotNil(t, rej)
	assert.Equal(t, http.StatusTooManyRequests, rej.status, "the relayed bucket is spent")

	agent, rej = f.srv.authenticate(context.Background(), direct, hsUUIDA, hsKeyA)
	require.Nil(t, rej, "the direct loopback bucket is untouched")
	assert.Equal(t, hsUUIDA, agent.UUID)
}
