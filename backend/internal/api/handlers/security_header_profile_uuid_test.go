package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// headerProfileRouterWithManager returns a router with the security header routes, a handler whose proxy apply is
// mgr, and the database behind them.
func headerProfileRouterWithManager(t *testing.T, mgr CaddyConfigManager) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.SecurityHeaderProfile{}, &models.ProxyHost{}))
	router := gin.New()
	registerSecurityHeadersRoutesForTest(router.Group("/"), NewSecurityHeadersHandler(db, mgr))
	return router, db
}

// seedCustomHeaderProfile stores an editable profile and returns it as stored.
func seedCustomHeaderProfile(t *testing.T, db *gorm.DB, name string) models.SecurityHeaderProfile {
	t.Helper()
	profile := models.SecurityHeaderProfile{UUID: uuid.NewString(), Name: name}
	require.NoError(t, db.Create(&profile).Error)
	return profile
}

// seedHostUsingProfile stores a proxy host that uses the profile.
func seedHostUsingProfile(t *testing.T, db *gorm.DB, profileID uint) {
	t.Helper()
	host := models.ProxyHost{
		UUID:                    uuid.NewString(),
		DomainNames:             fmt.Sprintf("host-%s.example.com", uuid.NewString()[:8]),
		ForwardHost:             "localhost",
		ForwardPort:             8080,
		SecurityHeaderProfileID: &profileID,
	}
	require.NoError(t, db.Create(&host).Error)
}

func serveHeaderProfileRequest(router *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestHeaderProfileNumericIDIsNotFound(t *testing.T) {
	router, db := headerProfileRouterWithManager(t, nil)
	profile := seedCustomHeaderProfile(t, db, "Numeric Probe")
	numeric := fmt.Sprintf("/security/headers/profiles/%d", profile.ID)

	assert.Equal(t, http.StatusNotFound, serveHeaderProfileRequest(router, http.MethodGet, numeric, "").Code)
	assert.Equal(t, http.StatusNotFound, serveHeaderProfileRequest(router, http.MethodPut, numeric, `{"name":"x"}`).Code)
	assert.Equal(t, http.StatusNotFound, serveHeaderProfileRequest(router, http.MethodDelete, numeric, "").Code)
}

func TestHeaderProfileUUIDAddressesProfile(t *testing.T) {
	router, db := headerProfileRouterWithManager(t, nil)
	profile := seedCustomHeaderProfile(t, db, "Addressed By Uuid")
	path := "/security/headers/profiles/" + profile.UUID

	assert.Equal(t, http.StatusOK, serveHeaderProfileRequest(router, http.MethodGet, path, "").Code)
	assert.Equal(t, http.StatusOK, serveHeaderProfileRequest(router, http.MethodPut, path, `{"name":"Renamed"}`).Code)
	assert.Equal(t, http.StatusOK, serveHeaderProfileRequest(router, http.MethodDelete, path, "").Code)
}

func TestHeaderProfileEditReachesHostsThatUseIt(t *testing.T) {
	mgr := &countingCaddyManager{}
	router, db := headerProfileRouterWithManager(t, mgr)
	profile := seedCustomHeaderProfile(t, db, "Shared")
	seedHostUsingProfile(t, db, profile.ID)

	w := serveHeaderProfileRequest(router, http.MethodPut, "/security/headers/profiles/"+profile.UUID, `{"name":"Shared"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, mgr.calls, "the proxy is applied once so a host that uses the profile picks the edit up")
}

func TestHeaderProfileEditWithoutHostsSkipsApply(t *testing.T) {
	mgr := &countingCaddyManager{}
	router, db := headerProfileRouterWithManager(t, mgr)
	profile := seedCustomHeaderProfile(t, db, "Unused")

	w := serveHeaderProfileRequest(router, http.MethodPut, "/security/headers/profiles/"+profile.UUID, `{"name":"Unused, renamed"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Zero(t, mgr.calls, "a profile no host uses is in no proxy configuration")
}

func TestHeaderProfileEditRefusedByProxyIsPutBack(t *testing.T) {
	mgr := &countingCaddyManager{applyErr: errors.New("caddy refused the config")}
	router, db := headerProfileRouterWithManager(t, mgr)
	profile := seedCustomHeaderProfile(t, db, "Original")
	seedHostUsingProfile(t, db, profile.ID)

	w := serveHeaderProfileRequest(router, http.MethodPut, "/security/headers/profiles/"+profile.UUID, `{"name":"Refused"}`)

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "proxy_apply_failed")
	var stored models.SecurityHeaderProfile
	require.NoError(t, db.First(&stored, profile.ID).Error)
	assert.Equal(t, "Original", stored.Name, "the refused edit is put back")
}

func TestHeaderProfileEditAnswersStoredRow(t *testing.T) {
	router, db := headerProfileRouterWithManager(t, nil)
	profile := seedCustomHeaderProfile(t, db, "Stored")

	w := serveHeaderProfileRequest(router, http.MethodPut, "/security/headers/profiles/"+profile.UUID, `{"name":"Stored again"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var answer struct {
		Profile models.SecurityHeaderProfile `json:"profile"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &answer))
	assert.Equal(t, profile.UUID, answer.Profile.UUID)
	assert.Equal(t, "Stored again", answer.Profile.Name)
}

func TestBulkApplyAssignsProfileByUUID(t *testing.T) {
	router, db := setupTestRouterForSecurityHeaders(t)
	profile := seedCustomHeaderProfile(t, db, "Bulk By Uuid")
	host := models.ProxyHost{UUID: uuid.NewString(), DomainNames: "bulk-uuid.test.com", ForwardHost: "localhost", ForwardPort: 8002}
	require.NoError(t, db.Create(&host).Error)

	body := fmt.Sprintf(`{"host_uuids":[%q],"security_header_profile_id":%q}`, host.UUID, profile.UUID)
	w := serveHeaderProfileRequest(router, http.MethodPut, "/api/v1/proxy-hosts/bulk-update-security-headers", body)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated models.ProxyHost
	require.NoError(t, db.First(&updated, "uuid = ?", host.UUID).Error)
	require.NotNil(t, updated.SecurityHeaderProfileID)
	assert.Equal(t, profile.ID, *updated.SecurityHeaderProfileID)
}

func TestBulkApplyRejectsUnknownProfileUUID(t *testing.T) {
	router, db := setupTestRouterForSecurityHeaders(t)
	host := models.ProxyHost{UUID: uuid.NewString(), DomainNames: "bulk-unknown.test.com", ForwardHost: "localhost", ForwardPort: 8003}
	require.NoError(t, db.Create(&host).Error)

	body := fmt.Sprintf(`{"host_uuids":[%q],"security_header_profile_id":%q}`, host.UUID, uuid.NewString())
	w := serveHeaderProfileRequest(router, http.MethodPut, "/api/v1/proxy-hosts/bulk-update-security-headers", body)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "security header profile not found")
}
