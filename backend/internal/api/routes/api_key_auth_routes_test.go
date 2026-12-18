package routes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
)

// keyFixture signs in through the real router. createKey generates an API key through the session route.
type keyFixture struct {
	t     *testing.T
	app   *throttledApp
	user  *models.User
	token string
}

func newKeyFixture(t *testing.T, cfg config.Config) *keyFixture {
	t.Helper()
	app := newThrottledApp(t, cfg)
	u, token := app.createUser(models.RoleAdmin)
	return &keyFixture{t: t, app: app, user: u, token: token}
}

func (f *keyFixture) createKey() string {
	f.t.Helper()
	w := f.app.do(http.MethodPost, "/api/v1/user/api-key", f.token, "", nil)
	require.Equal(f.t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		APIKey string `json:"api_key"`
	}
	require.NoError(f.t, json.Unmarshal(w.Body.Bytes(), &body))
	require.True(f.t, strings.HasPrefix(body.APIKey, "charon_"))
	return body.APIKey
}

// request sends a request with optional Authorization header and auth_token cookie, from an address that is not a
// trusted proxy.
func (f *keyFixture) request(method, path, header, cookie string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set("Content-Type", "application/json")
	if header != "" {
		req.Header.Set("Authorization", "Bearer "+header)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "auth_token", Value: cookie, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	}
	w := httptest.NewRecorder()
	f.app.router.ServeHTTP(w, req)
	return w
}

func (f *keyFixture) get(path, header string) *httptest.ResponseRecorder {
	return f.request(http.MethodGet, path, header, "")
}

func TestAPIKey_HeaderCredentialAuthenticatesReadRoutes(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()

	w := f.get("/api/v1/proxy-hosts", key)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	me := f.get("/api/v1/auth/me", key)
	require.Equal(t, http.StatusOK, me.Code)
	assert.Contains(t, me.Body.String(), `"auth_method":"api_key"`)

	profile := f.get("/api/v1/user/profile", key)
	require.Equal(t, http.StatusOK, profile.Code)
	assert.Contains(t, profile.Body.String(), `"auth_method":"api_key"`)
	assert.Contains(t, profile.Body.String(), `"api_key_prefix":"`+key[:12]+`"`)
	assert.NotContains(t, profile.Body.String(), key)
}

func TestAPIKey_SessionOnlyRoutesAnswer403SessionRequired(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()

	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/user/api-key"},
		{http.MethodDelete, "/api/v1/user/api-key"},
		{http.MethodPost, "/api/v1/user/profile"},
		{http.MethodPost, "/api/v1/auth/change-password"},
		{http.MethodPost, "/api/v1/auth/refresh"},
		{http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodPost, "/api/v1/auth/forward-auth/session"},
		{http.MethodPost, "/api/v1/proxy-hosts/00000000-0000-0000-0000-000000000000/duplicate"},
	} {
		w := f.request(route.method, route.path, key, "")
		assert.Equal(t, http.StatusForbidden, w.Code, "%s %s", route.method, route.path)
		assert.JSONEq(t, `{"error":"This action requires signing in with a password","error_code":"session_required"}`, w.Body.String(),
			"%s %s", route.method, route.path)
	}

	// The key still works on a read route after the refusals, and the session revokes nothing.
	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", key).Code)
}

func TestAPIKey_RegenerateAndRevokeInvalidateKeys(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	old := f.createKey()
	fresh := f.createKey()

	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", old).Code, "the previous key stops working")
	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", fresh).Code)

	w := f.app.do(http.MethodDelete, "/api/v1/user/api-key", f.token, "", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"has_api_key":false}`, w.Body.String())
	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", fresh).Code, "a revoked key works nowhere")
}

func TestAPIKey_DisabledAndDeletedUsersLoseTheirKey(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()
	require.NoError(t, f.app.db.Model(&models.User{}).Where("id = ?", f.user.ID).Update("enabled", false).Error)
	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", key).Code)

	require.NoError(t, f.app.db.Model(&models.User{}).Where("id = ?", f.user.ID).Update("enabled", true).Error)
	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", key).Code, "re-enabling restores the key")

	require.NoError(t, f.app.db.Delete(&models.User{}, f.user.ID).Error)
	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", key).Code)
}

func TestAPIKey_NeverAcceptedFromCookieQueryOrGatewayRoutes(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()

	cookieW := f.request(http.MethodGet, "/api/v1/proxy-hosts", "", key)
	assert.Equal(t, http.StatusUnauthorized, cookieW.Code, "a key in the auth cookie is not a credential")

	queryW := f.request(http.MethodGet, "/api/v1/proxy-hosts?access_token="+key, "", "")
	assert.Equal(t, http.StatusUnauthorized, queryW.Code, "a key in the query string is not a credential")

	verifyW := f.request(http.MethodGet, "/api/v1/auth/verify", key, "")
	// Without a verified Caddy hop the gateway check refuses the request before it reads anything; the key must not pass.
	assert.NotEqual(t, http.StatusOK, verifyW.Code, "the gateway check never accepts an Authorization header")
	assert.NotContains(t, verifyW.Header().Get("X-Forwarded-User"), f.user.Email)

	statusW := f.request(http.MethodGet, "/api/v1/auth/status", key, "")
	assert.Contains(t, statusW.Body.String(), `"authenticated":false`, "the status check reads session tokens only")
}

func TestAPIKey_BadKeyWithValidSessionCookieIs401(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	bogus := "charon_" + strings.Repeat("Q", 43)

	w := f.request(http.MethodGet, "/api/v1/proxy-hosts", bogus, f.token)

	assert.Equal(t, http.StatusUnauthorized, w.Code, "a wrong key is not rescued by a valid cookie")
}

func TestAPIKey_SessionHeaderIgnoresKeyInCookie(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()

	// A valid session in the header wins over a key placed in the cookie.
	w := f.request(http.MethodGet, "/api/v1/auth/me", f.token, key)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"auth_method":"session"`)
}

func TestAPIKey_BadKeysSpendLoginBudgetThenReturn429(t *testing.T) {
	cfg := testConfig(t, config.Config{Security: config.SecurityConfig{AuthRateLimit: config.AuthRateLimitConfig{
		LoginRequests: 2, LoginWindowSec: 600, SessionRequests: 60, SessionWindowSec: 60,
	}}})
	f := newKeyFixture(t, cfg)
	bogus := "charon_" + strings.Repeat("R", 43)

	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", bogus).Code)
	assert.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", bogus).Code)
	limited := f.get("/api/v1/proxy-hosts", bogus)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.NotEmpty(t, limited.Header().Get("Retry-After"))
}

func TestAPIKey_ValidKeyUsesItsOwnBudget(t *testing.T) {
	cfg := testConfig(t, config.Config{Security: config.SecurityConfig{AuthRateLimit: config.AuthRateLimitConfig{
		LoginRequests: 10, LoginWindowSec: 600, SessionRequests: 60, SessionWindowSec: 60,
		ScriptRequests: 2, ScriptWindowSec: 60,
	}}})
	f := newKeyFixture(t, cfg)
	key := f.createKey()

	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", key).Code)
	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", key).Code)
	assert.Equal(t, http.StatusTooManyRequests, f.get("/api/v1/proxy-hosts", key).Code)
}

func TestAPIKey_LogsNeverHoldTheKeyOrItsHash(t *testing.T) {
	hook := logtest.NewLocal(logger.Log().Logger)
	t.Cleanup(func() { hook.Reset() })
	cfg := testConfig(t, config.Config{Security: config.SecurityConfig{AuthRateLimit: config.AuthRateLimitConfig{
		LoginRequests: 1, LoginWindowSec: 600, SessionRequests: 60, SessionWindowSec: 60,
	}}})
	f := newKeyFixture(t, cfg)
	key := f.createKey()
	sum := sha256.Sum256([]byte(key))
	hash := hex.EncodeToString(sum[:])

	for range 3 {
		f.get("/api/v1/proxy-hosts", key)
		f.get("/api/v1/proxy-hosts", "charon_"+strings.Repeat("S", 43))
	}
	f.request(http.MethodPost, "/api/v1/user/api-key", key, "")

	require.NotEmpty(t, hook.AllEntries())
	for _, e := range hook.AllEntries() {
		line, err := e.String()
		require.NoError(t, err)
		assert.NotContains(t, line, key)
		assert.NotContains(t, line, hash)
		assert.NotContains(t, line, key[len("charon_"):])
	}
	assert.True(t, hasWarn(hook), "throttle denials are still logged")
}

func hasWarn(hook *logtest.Hook) bool {
	for _, e := range hook.AllEntries() {
		if e.Level == logrus.WarnLevel {
			return true
		}
	}
	return false
}

// TestAPIKey_EverySessionOnlyRouteRefusesKey sends a valid key to every mounted route the policy table marks
// session-only. The table alone is not enough: each mounted route must actually refuse the key before its handler
// runs. Emergency token routes sit outside the resolver and refuse the key by having no caller at all.
func TestAPIKey_EverySessionOnlyRouteRefusesKey(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{EncryptionKey: inventoryEncryptionKey}))
	key := f.createKey()

	checked := 0
	for _, route := range f.app.router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/") || middleware.CredentialRouteClass(route.Method, route.Path) != middleware.CredentialSessionOnly {
			continue
		}
		checked++
		t.Run(route.Method+" "+route.Path, func(t *testing.T) {
			req := httptest.NewRequest(route.Method, materializeRoutePath(route.Path), strings.NewReader("{}"))
			req.RemoteAddr = "198.51.100.7:4000"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+key)
			w := httptest.NewRecorder()
			f.app.router.ServeHTTP(w, req)

			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, w.Code,
				"session-only route must not run for an API key; body: %s", w.Body.String())
			assert.NotContains(t, w.Body.String(), key)
		})
	}
	require.NotZero(t, checked, "the policy table must mark some mounted routes session-only")
}

// countKeyLookups counts the queries that look a presented key up by its hash on the test database.
func countKeyLookups(t *testing.T, f *keyFixture) *int {
	t.Helper()
	lookups := new(int)
	require.NoError(t, f.app.db.Callback().Query().After("gorm:query").Register("test:count_key_lookups", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "api_key_hash") {
			*lookups++
		}
	}))
	return lookups
}

// TestAPIKey_SpentLoginBudgetSkipsKeyLookup checks R2.4 in the real wiring: with the client's login budget spent, a
// request with a valid key performs no key lookup, and the strict route answers 429 from the budget alone.
func TestAPIKey_SpentLoginBudgetSkipsKeyLookup(t *testing.T) {
	cfg := testConfig(t, config.Config{Security: config.SecurityConfig{AuthRateLimit: config.AuthRateLimitConfig{
		LoginRequests: 1, LoginWindowSec: 600, SessionRequests: 60, SessionWindowSec: 60,
		ScriptRequests: 100, ScriptWindowSec: 60,
	}}})
	f := newKeyFixture(t, cfg)
	key := f.createKey()
	bogus := "charon_" + strings.Repeat("S", 43)
	require.Equal(t, http.StatusUnauthorized, f.get("/api/v1/proxy-hosts", bogus).Code)

	lookups := countKeyLookups(t, f)
	limited := f.get("/api/v1/proxy-hosts", key)
	assert.Equal(t, http.StatusTooManyRequests, limited.Code)
	assert.Zero(t, *lookups, "a spent login budget must refuse the key before any lookup")
}

// TestAPIKey_ValidKeyIsLookedUpOncePerRequest checks that Optional and the strict check on the same request share one
// lookup.
func TestAPIKey_ValidKeyIsLookedUpOncePerRequest(t *testing.T) {
	f := newKeyFixture(t, testConfig(t, config.Config{}))
	key := f.createKey()

	lookups := countKeyLookups(t, f)
	assert.Equal(t, http.StatusOK, f.get("/api/v1/proxy-hosts", key).Code)
	assert.Equal(t, 1, *lookups)
}
