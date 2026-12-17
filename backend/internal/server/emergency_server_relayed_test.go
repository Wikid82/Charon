package server

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
	charonlogger "github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// TestEmergencyServer_RelayedResetIsRefusedAndLogsThePeer drives the reset through the server's own router, as the
// listener runs it. A request that carries the relay marker is an unknown client, so the default management ranges
// refuse it even though the delivering peer is loopback. The access log names that peer, not the unknown address. The
// same loopback request without the marker is still accepted.
func TestEmergencyServer_RelayedResetIsRefusedAndLogsThePeer(t *testing.T) {
	emergencyToken := "test-emergency-token-for-testing-32chars"
	t.Setenv("CHARON_EMERGENCY_TOKEN", emergencyToken)

	buf := &bytes.Buffer{}
	charonlogger.Init(false, buf)
	t.Cleanup(func() { charonlogger.Init(false, io.Discard) })

	server := NewEmergencyServer(setupTestDB(t), config.EmergencyConfig{Enabled: true, BindAddress: "127.0.0.1:0"})
	require.NoError(t, server.Start())
	t.Cleanup(func() { _ = server.Stop(context.Background()) })
	time.Sleep(100 * time.Millisecond)

	send := func(relayed bool) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://%s/emergency/security-reset", server.GetAddr()), http.NoBody)
		require.NoError(t, err)
		req.Header.Set("X-Emergency-Token", emergencyToken)
		if relayed {
			req.Header.Set(selfhop.HeaderRelayed, "test-instance")
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	assert.Equal(t, http.StatusForbidden, send(true), "a relayed request is an unknown client and is refused")

	var requestLine string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "Emergency server request") && strings.Contains(line, "security-reset") {
			requestLine = line
		}
	}
	require.NotEmpty(t, requestLine, "the access log records the reset")
	assert.Contains(t, requestLine, "127.0.0.1", "the log names the delivering peer")
	assert.NotContains(t, requestLine, "0.0.0.0", "the log does not name the unknown address")

	assert.Equal(t, http.StatusOK, send(false), "a loopback request without the marker is unchanged")
}
