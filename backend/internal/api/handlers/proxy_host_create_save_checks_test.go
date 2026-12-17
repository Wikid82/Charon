package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// postCreateChecksPayload sends payload to the create route and returns the response.
func postCreateChecksPayload(t *testing.T, router http.Handler, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

// createPayload is a valid create body for domain; the caller overrides the fields under test.
func createChecksPayload(domain string, overrides map[string]any) map[string]any {
	payload := map[string]any{
		"name":           domain,
		"domain_names":   domain,
		"forward_scheme": "http",
		"forward_host":   "10.0.0.50",
		"forward_port":   8080,
		"enabled":        true,
	}
	for k, v := range overrides {
		payload[k] = v
	}
	return payload
}

// TestProxyHostCreateAcceptsForwardPortInTheUpdateForms checks: a create reads forward_port
// in the same forms as an update, so a numeric string is stored as its number.
func TestProxyHostCreateAcceptsForwardPortInTheUpdateForms(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	resp := postCreateChecksPayload(t, router, createChecksPayload("port-string.example.com", map[string]any{"forward_port": "8080"}))
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())
	var stored models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "port-string.example.com").First(&stored).Error)
	assert.Equal(t, 8080, stored.ForwardPort)
}

// TestProxyHostCreateRefusesForwardPortInTheUpdateTexts checks on create: the texts are the ones
// the update path returns.
func TestProxyHostCreateRefusesForwardPortInTheUpdateTexts(t *testing.T) {
	t.Parallel()
	router, _ := setupTestRouter(t)

	cases := []struct {
		name string
		port any
		text string
	}{
		{name: "zero", port: 0, text: "invalid forward_port: must be between 1 and 65535"},
		{name: "negative", port: -1, text: "invalid forward_port: must be between 1 and 65535"},
		{name: "too large", port: 70000, text: "invalid forward_port: must be between 1 and 65535"},
		{name: "zero string", port: "0", text: "invalid forward_port: must be between 1 and 65535"},
		{name: "non-numeric string", port: "abc", text: "invalid forward_port: must be an integer"},
	}
	for i, tc := range cases {
		resp := postCreateChecksPayload(t, router, createChecksPayload("port-refused-"+tc.name+".example.com", map[string]any{"forward_port": tc.port}))
		require.Equal(t, http.StatusBadRequest, resp.Code, tc.name)
		assert.Contains(t, resp.Body.String(), tc.text, "case %d (%s)", i, tc.name)
	}
}

// TestProxyHostCreateRefusesForwardHostWithPort checks through the API: the create answers 400 with the host
// rule text and stores nothing.
func TestProxyHostCreateRefusesForwardHostWithPort(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)

	resp := postCreateChecksPayload(t, router, createChecksPayload("echo-port.example.com", map[string]any{"forward_host": "upstream-echo:abc"}))
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	assert.Contains(t, resp.Body.String(), "forward host must be a host name or IP address without a scheme or port; use the scheme and port fields")

	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("domain_names = ?", "echo-port.example.com").Count(&count).Error)
	assert.Zero(t, count)
}
