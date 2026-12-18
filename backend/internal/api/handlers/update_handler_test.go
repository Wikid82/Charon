package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/services"
)

func TestUpdateHandler_Check(t *testing.T) {
	// Mock GitHub API
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v1.0.0","html_url":"https://github.com/example/repo/releases/tag/v1.0.0"}`))
	}))
	defer server.Close()

	// Setup Service
	svc := services.NewUpdateService()
	err := svc.SetAPIURL(server.URL + "/releases/latest")
	assert.NoError(t, err)
	svc.SetHTTPClient(server.Client())
	// Unversioned builds never report an update, so pin a SemVer running version.
	svc.SetCurrentVersion("0.9.0")

	// Setup Handler
	h := NewUpdateHandler(svc)

	// Setup Router
	r := gin.New()
	r.GET("/api/v1/update", h.Check)

	// Test Request
	req := httptest.NewRequest(http.MethodGet, "/api/v1/update", http.NoBody)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	assert.Equal(t, http.StatusOK, resp.Code)

	var info services.UpdateInfo
	err = json.Unmarshal(resp.Body.Bytes(), &info)
	assert.NoError(t, err)
	assert.True(t, info.Available) // 0.9.0 is older than the v1.0.0 tag
	assert.Equal(t, "v1.0.0", info.LatestVersion)

	// Test Failure
	serverError := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer serverError.Close()

	svcError := services.NewUpdateService()
	err = svcError.SetAPIURL(serverError.URL)
	assert.NoError(t, err)
	svcError.SetHTTPClient(serverError.Client())
	hError := NewUpdateHandler(svcError)

	rError := gin.New()
	rError.GET("/api/v1/update", hError.Check)

	reqError := httptest.NewRequest(http.MethodGet, "/api/v1/update", http.NoBody)
	respError := httptest.NewRecorder()
	rError.ServeHTTP(respError, reqError)

	assert.Equal(t, http.StatusOK, respError.Code)
	var infoError services.UpdateInfo
	err = json.Unmarshal(respError.Body.Bytes(), &infoError)
	assert.NoError(t, err)
	assert.False(t, infoError.Available)

	// Test Client Error (Invalid URL)
	// Note: This will now fail validation at SetAPIURL, which is expected
	// The invalid URL won't pass our security checks
	svcClientError := services.NewUpdateService()
	err = svcClientError.SetAPIURL("http://localhost:1/invalid")
	require.NoError(t, err, "the loopback test URL is accepted by SetAPIURL")
	hClientError := NewUpdateHandler(svcClientError)

	rClientError := gin.New()
	rClientError.GET("/api/v1/update", hClientError.Check)

	reqClientError := httptest.NewRequest(http.MethodGet, "/api/v1/update", http.NoBody)
	respClientError := httptest.NewRecorder()
	rClientError.ServeHTTP(respClientError, reqClientError)

	// CheckForUpdates returns error on client failure
	// Handler returns 500 on error
	assert.Equal(t, http.StatusInternalServerError, respClientError.Code)
}
