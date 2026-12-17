package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services/remotestorage"
)

func newOAuthHandlerTestEncryption(t *testing.T) *crypto.EncryptionService {
	t.Helper()
	enc, err := crypto.NewEncryptionService("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
	require.NoError(t, err)
	return enc
}

func setPublicURL(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Create(&models.Setting{Key: "app.public_url", Value: "https://charon.example.com", Type: "string", Category: "general"}).Error)
}

func createOAuthTarget(t *testing.T, router httpHandlerHelper, targetType string, config, secrets map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"name":    "Test Target",
		"type":    targetType,
		"enabled": true,
		"config":  config,
		"secrets": secrets,
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	uuid, _ := resp["uuid"].(string)
	require.NotEmpty(t, uuid)
	return uuid
}

// httpHandlerHelper is the minimal surface createOAuthTarget needs — both
// *gin.Engine (returned by setupBackupRemoteHandlerTest) satisfy
// http.Handler.
type httpHandlerHelper interface {
	ServeHTTP(w http.ResponseWriter, r *http.Request)
}

func TestOAuthStart_PublicURLNotConfigured_Returns400(t *testing.T) {
	router, _ := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "public_url_not_configured", resp["error_code"])
}

func TestOAuthStart_Success_ReturnsAuthorizeURL(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Contains(t, resp["authorize_url"], "dropbox.com/oauth2/authorize")
}

func TestOAuthCallback_InvalidState_Returns400(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/remote-targets/oauth/dropbox/callback?state=never-issued&code=abc", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "invalid_oauth_state", resp["error_code"])
}

func TestOAuthCallback_ProviderDenied_RedirectsWithErrorMessage(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	var startResp map[string]any
	require.NoError(t, json.Unmarshal(startRec.Body.Bytes(), &startResp))
	authorizeURL, _ := startResp["authorize_url"].(string)
	parsed, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	state := parsed.Query().Get("state")
	require.NotEmpty(t, state)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/remote-targets/oauth/dropbox/callback?state="+url.QueryEscape(state)+"&error=access_denied", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusFound, rec.Code)
	location := rec.Header().Get("Location")
	assert.True(t, strings.HasPrefix(location, "https://charon.example.com/tasks/backups?"))
	assert.Contains(t, location, "oauth_result=error")
	assert.Contains(t, location, "message=authorization_denied")
}

func TestOAuthCallback_State_IsSingleUse(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, startReq)
	var startResp map[string]any
	require.NoError(t, json.Unmarshal(startRec.Body.Bytes(), &startResp))
	authorizeURL, _ := startResp["authorize_url"].(string)
	parsed, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	state := parsed.Query().Get("state")

	// First use: provider-denied path, doesn't require a real token
	// exchange, but does consume the state.
	req1 := httptest.NewRequest(http.MethodGet, "/api/v1/backups/remote-targets/oauth/dropbox/callback?state="+url.QueryEscape(state)+"&error=access_denied", http.NoBody)
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusFound, rec1.Code)

	// Replay: the same state must now be rejected outright.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/backups/remote-targets/oauth/dropbox/callback?state="+url.QueryEscape(state)+"&code=abc", http.NoBody)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusBadRequest, rec2.Code)
	var resp2 map[string]any
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, "invalid_oauth_state", resp2["error_code"])
}

// TestOAuthCallback_TokenExchangeFailure_RedirectsWithSentinelMessage_NoRawErrorLeak
// is a Commit 5 hardening-pass test (spec §3.8 "error-path information
// leakage", §3.9 "token exchange failed"). A valid, unexpired, single-use
// `state` reaches CompleteOAuth, but the authorization code is bogus, so the
// token exchange fails. The token exchange is redirected at a local
// httptest.Server (via remotestorage.SetDropboxTokenURLForTesting) that
// returns a synthetic RFC 6749 §5.2 error response — no live network call
// to Dropbox's real API. Whatever the underlying failure looks like — the
// fake server rejecting the bogus code with an error body — the callback
// handler MUST reduce it to the fixed "token_exchange_failed" sentinel and
// never let any fragment of the real error (provider response body, the
// submitted code, wrapped Go error prefixes) leak into the URL the browser
// is redirected to.
func TestOAuthCallback_TokenExchangeFailure_RedirectsWithSentinelMessage_NoRawErrorLeak(t *testing.T) {
	fakeDropboxOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"authorization code is invalid or expired"}`))
	}))
	defer fakeDropboxOAuth.Close()
	restoreTokenURL := remotestorage.SetDropboxTokenURLForTesting(fakeDropboxOAuth.URL)
	defer restoreTokenURL()

	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	var startResp map[string]any
	require.NoError(t, json.Unmarshal(startRec.Body.Bytes(), &startResp))
	authorizeURL, _ := startResp["authorize_url"].(string)
	parsed, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	state := parsed.Query().Get("state")
	require.NotEmpty(t, state)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/backups/remote-targets/oauth/dropbox/callback?state="+url.QueryEscape(state)+"&code=bogus-authorization-code-value",
		http.NoBody,
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusFound, rec.Code)
	location := rec.Header().Get("Location")
	assert.True(t, strings.HasPrefix(location, "https://charon.example.com/tasks/backups?"))
	assert.Contains(t, location, "oauth_result=error")
	assert.Contains(t, location, "message=token_exchange_failed")

	// The actual leakage check: none of the raw exchange-failure detail
	// (the bogus code we sent, common OAuth2 provider/error-wrapping
	// vocabulary) may appear anywhere in the redirect target.
	for _, leaked := range []string{"bogus-authorization-code-value", "invalid_grant", "oauth2:", "dropbox:", "exchange oauth code"} {
		assert.NotContains(t, location, leaked, "callback redirect must not leak raw provider/exchange error detail")
	}
}

// TestOAuthCallback_Success_RedirectsToTasksBackupsPath is the addendum
// (spec §10) regression test for the OAuth callback redirect-path bug: the
// frontend route is nested at /tasks/backups (App.tsx), not a top-level
// /backups, so a successful token exchange must redirect there — previously
// untested branch (line ~333 of backup_remote_handler.go).
func TestOAuthCallback_Success_RedirectsToTasksBackupsPath(t *testing.T) {
	fakeDropboxOAuth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"access_token":"fake-access-token","token_type":"bearer","refresh_token":"fake-refresh-token","expires_in":14400}`))
	}))
	defer fakeDropboxOAuth.Close()
	restoreTokenURL := remotestorage.SetDropboxTokenURLForTesting(fakeDropboxOAuth.URL)
	defer restoreTokenURL()

	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/start", http.NoBody)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, startReq)
	require.Equal(t, http.StatusOK, startRec.Code)
	var startResp map[string]any
	require.NoError(t, json.Unmarshal(startRec.Body.Bytes(), &startResp))
	authorizeURL, _ := startResp["authorize_url"].(string)
	parsed, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	state := parsed.Query().Get("state")
	require.NotEmpty(t, state)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/backups/remote-targets/oauth/dropbox/callback?state="+url.QueryEscape(state)+"&code=valid-authorization-code",
		http.NoBody,
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusFound, rec.Code, rec.Body.String())
	location := rec.Header().Get("Location")
	assert.True(t, strings.HasPrefix(location, "https://charon.example.com/tasks/backups?oauth_result=success"), "unexpected redirect: %s", location)
	assert.Contains(t, location, "provider=dropbox")

	parsedLocation, err := url.Parse(location)
	require.NoError(t, err)
	assert.NotEmpty(t, parsedLocation.Query().Get("target"))
}

func TestOAuthDisconnect_Success(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	uuid := createOAuthTarget(t, router, "dropbox",
		map[string]any{"dropbox": map[string]any{"app_key": "app-key"}},
		map[string]any{"oauth_client_secret": "app-secret"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/disconnect", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "not_connected", resp["oauth_status"])
}

func TestOAuthDisconnect_UnsupportedType_ReturnsError(t *testing.T) {
	router, _ := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))

	uuid := createOAuthTarget(t, router, "sftp",
		map[string]any{"host": "203.0.113.5"},
		map[string]any{"password": "x"})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/backups/remote-targets/"+uuid+"/oauth/disconnect", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.NotEqual(t, http.StatusOK, rec.Code)
}

func TestListRemoteTargets_IncludesOAuthStatusField(t *testing.T) {
	router, db := setupBackupRemoteHandlerTest(t, newOAuthHandlerTestEncryption(t))
	setPublicURL(t, db)

	createOAuthTarget(t, router, "google_drive",
		map[string]any{"google_drive": map[string]any{"client_id": "client-id"}},
		map[string]any{"oauth_client_secret": "client-secret"})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/backups/remote-targets", http.NoBody)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp, 1)
	assert.Equal(t, "not_connected", resp[0]["oauth_status"])
	assert.NotContains(t, resp[0], "oauth_client_secret")
	assert.NotContains(t, resp[0], "oauth_access_token")
}
