package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
)

// setupForwardAuthHandlerTest returns a router with the sign-in gateway settings routes and a database ready to hold
// a configured public URL and proxy hosts.
func setupForwardAuthHandlerTest(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	return setupForwardAuthHandlerTestWith(t, nil)
}

// setupForwardAuthHandlerTestWith is setupForwardAuthHandlerTest with a proxy manager that is applied after each cookie domain change.
func setupForwardAuthHandlerTestWith(t *testing.T, mgr CaddyConfigManager) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{},
		&models.Location{},
		&models.Setting{},
		&models.SecurityAudit{},
	))
	svc := services.NewForwardAuthService(db)
	svc.SetDeployment(true, "8080")
	h := NewForwardAuthHandler(svc, mgr)

	r := gin.New()
	attachTestAdminRole(r)
	api := r.Group("/api/v1")
	api.GET("/security/forward-auth", h.Get)
	api.PUT("/security/forward-auth", LimitSmallJSONBody(), h.Put)
	return r, db
}

func setHandlerTestSetting(t *testing.T, db *gorm.DB, key, value string) {
	t.Helper()
	require.NoError(t, db.Where("key = ?", key).Delete(&models.Setting{}).Error)
	require.NoError(t, db.Create(&models.Setting{Key: key, Value: value, Type: "string", Category: "test"}).Error)
}

func doForwardAuthRequest(t *testing.T, r *gin.Engine, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/security/forward-auth", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestForwardAuthGet_ReportsStatusContract(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setHandlerTestSetting(t, db, services.ForwardAuthCookieDomainKey, "example.com")

	w := doForwardAuthRequest(t, r, http.MethodGet, "")
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "example.com", body["cookie_domain"])
	assert.Equal(t, "https://portal.example.com", body["public_url"])
	assert.Equal(t, true, body["ready"])
	assert.Equal(t, float64(0), body["protected_hosts"])
	assert.Equal(t, []any{}, body["problems"])
}

func TestForwardAuthGet_ListsProblemCodes(t *testing.T) {
	t.Parallel()
	r, _ := setupForwardAuthHandlerTest(t)

	w := doForwardAuthRequest(t, r, http.MethodGet, "")
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Ready    bool `json:"ready"`
		Problems []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"problems"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.False(t, body.Ready)
	codes := make([]string, 0, len(body.Problems))
	for _, p := range body.Problems {
		assert.NotEmpty(t, p.Message)
		codes = append(codes, p.Code)
	}
	assert.Contains(t, codes, "cookie_domain_missing")
	assert.Contains(t, codes, "public_url_missing")
}

func TestForwardAuthPut_SavesCookieDomain(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")

	w := doForwardAuthRequest(t, r, http.MethodPut, `{"cookie_domain":"example.com"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "example.com", body["cookie_domain"])
	assert.Equal(t, true, body["ready"])
}

func TestForwardAuthPut_ClearsWhenNoHostsEnabled(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	setHandlerTestSetting(t, db, services.ForwardAuthCookieDomainKey, "example.com")

	w := doForwardAuthRequest(t, r, http.MethodPut, `{"cookie_domain":""}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"cookie_domain":""`)
}

func TestForwardAuthPut_RefusalsAreCoded(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setHandlerTestSetting(t, db, services.ForwardAuthCookieDomainKey, "example.com")
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "on-uuid", Name: "app", DomainNames: "app.example.com", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "far-uuid", Name: "far", DomainNames: "far.elsewhere.net", ForwardHost: "up", ForwardPort: 80, ForwardAuthEnabled: true,
	}).Error)

	tests := []struct {
		name      string
		body      string
		status    int
		code      string
		withHosts bool
	}{
		{name: "malformed JSON", body: `{"cookie_domain":`, status: http.StatusBadRequest},
		{name: "missing field", body: `{}`, status: http.StatusBadRequest, code: "invalid_cookie_domain"},
		{name: "public suffix", body: `{"cookie_domain":"co.uk"}`, status: http.StatusBadRequest, code: "invalid_cookie_domain"},
		{name: "clearing with hosts enabled", body: `{"cookie_domain":""}`, status: http.StatusConflict, code: "forward_auth_hosts_enabled"},
		{name: "domain outside an enabled host", body: `{"cookie_domain":"example.org"}`, status: http.StatusConflict, code: "forward_auth_domain_mismatch", withHosts: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doForwardAuthRequest(t, r, http.MethodPut, tt.body)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.code == "" {
				return
			}
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, tt.code, body["error_code"])
			assert.NotEmpty(t, body["error"])
			if tt.withHosts {
				hosts, ok := body["hosts"].([]any)
				require.True(t, ok, "mismatch refusal lists the offending hosts")
				require.Len(t, hosts, 2)
			}
		})
	}
}

func TestForwardAuthPut_StoreFailureIsInternalError(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	require.NoError(t, db.Migrator().DropTable(&models.Setting{}))

	w := doForwardAuthRequest(t, r, http.MethodPut, `{"cookie_domain":"example.com"}`)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

func TestForwardAuthGet_StoreFailureIsInternalError(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthHandlerTest(t)
	require.NoError(t, db.Migrator().DropTable(&models.ProxyHost{}))

	w := doForwardAuthRequest(t, r, http.MethodGet, "")
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// A cookie domain change re-applies the proxy configuration, because readiness decides which hosts get the check.
func TestForwardAuthPut_AppliesProxyConfig(t *testing.T) {
	t.Parallel()
	mgr := &wave4CaddyManager{}
	r, db := setupForwardAuthHandlerTestWith(t, mgr)
	setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")

	w := doForwardAuthRequest(t, r, http.MethodPut, `{"cookie_domain":"example.com"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, mgr.calls)
}

// A refused apply restores the previous cookie domain, so the stored state matches what Caddy runs.
func TestForwardAuthPut_RefusedApplyRestoresPreviousDomain(t *testing.T) {
	t.Parallel()
	mgr := &wave4CaddyManager{err: errors.New("caddy refused")}
	r, db := setupForwardAuthHandlerTestWith(t, mgr)
	setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
	setHandlerTestSetting(t, db, services.ForwardAuthCookieDomainKey, "example.com")

	w := doForwardAuthRequest(t, r, http.MethodPut, `{"cookie_domain":"portal.example.com"}`)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, 1, mgr.calls)

	get := doForwardAuthRequest(t, r, http.MethodGet, "")
	require.Equal(t, http.StatusOK, get.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(get.Body.Bytes(), &body))
	assert.Equal(t, "example.com", body["cookie_domain"])
}
