package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// postProxyHostPayload sends a create request for body and returns the recorded response.
func postProxyHostPayload(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	router, _ := setupTestRouterWithReferenceTables(t)
	payload, err := json.Marshal(body)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

func TestProxyHostCreate_RefusesReservedForwardHost(t *testing.T) {
	t.Parallel()

	resp := postProxyHostPayload(t, map[string]any{
		"name":           "Reserved Forward Host",
		"domain_names":   "reserved-host.example.com",
		"forward_scheme": "http",
		"forward_host":   "x" + selfhop.SnapshotPlaceholder,
		"forward_port":   8080,
		"enabled":        true,
	})

	assert.Equal(t, http.StatusBadRequest, resp.Code)
	assert.JSONEq(t, `{"error":"forward host contains reserved text"}`, resp.Body.String())
}

func TestProxyHostCreate_RefusesReservedLocationForwardHost(t *testing.T) {
	t.Parallel()

	resp := postProxyHostPayload(t, map[string]any{
		"name":           "Reserved Location Host",
		"domain_names":   "reserved-location.example.com",
		"forward_scheme": "http",
		"forward_host":   "localhost",
		"forward_port":   8080,
		"enabled":        true,
		"locations": []map[string]any{
			{"path": "/api", "forward_scheme": "http", "forward_host": "charon_self_hop_secret_redacted", "forward_port": 8080},
		},
	})

	assert.Equal(t, http.StatusBadRequest, resp.Code)
	assert.JSONEq(t, `{"error":"location forward host contains reserved text"}`, resp.Body.String())
}
