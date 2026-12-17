package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// putProxyHostPayload sends a PUT of payload to the host with uuid and returns the response.
func putProxyHostPayload(t *testing.T, router http.Handler, hostUUID string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/"+hostUUID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	return resp
}

// createLocationsHost creates a host through the API and returns its uuid.
func createLocationsHost(t *testing.T, router http.Handler, domain string) string {
	t.Helper()
	resp := postCreateChecksPayload(t, router, createChecksPayload(domain, nil))
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())
	var created models.ProxyHost
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &created))
	return created.UUID
}

// TestProxyHostUpdateRefusesLocationsThatAreNotAList covers a locations value other than a list or null: the answer is
// 400 invalid_request naming locations.
func TestProxyHostUpdateRefusesLocationsThatAreNotAList(t *testing.T) {
	t.Parallel()
	router, db := setupTestRouter(t)
	hostUUID := createLocationsHost(t, router, "locations-shape.example.com")

	resp := putProxyHostPayload(t, router, hostUUID, map[string]any{"name": "renamed", "locations": "/api"})
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	var body struct {
		ErrorCode string   `json:"error_code"`
		Fields    []string `json:"fields"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &body))
	assert.Equal(t, "invalid_request", body.ErrorCode)
	assert.Equal(t, []string{"locations"}, body.Fields)

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", hostUUID).First(&stored).Error)
	assert.NotEqual(t, "renamed", stored.Name, "a refused save writes nothing")
}

// TestProxyHostUpdateRefusesLocationListAboveTheCap covers a request whose list is above MaxLocationsPerHost: it is
// refused with the cap text before any name check.
func TestProxyHostUpdateRefusesLocationListAboveTheCap(t *testing.T) {
	t.Parallel()
	router, _ := setupTestRouter(t)
	hostUUID := createLocationsHost(t, router, "locations-cap.example.com")

	locations := make([]map[string]any, 0, 101)
	for i := range 101 {
		locations = append(locations, map[string]any{"path": fmt.Sprintf("/p%d", i), "forward_host": "10.0.0.60", "forward_port": 8080})
	}
	resp := putProxyHostPayload(t, router, hostUUID, map[string]any{"name": "capped", "locations": locations})
	require.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	assert.Contains(t, resp.Body.String(), "a proxy host can have at most 100 locations")
}
