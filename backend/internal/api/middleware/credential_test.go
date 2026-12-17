package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// credentialFixture wires a real database, auth service, key service and sign-in throttle, so a request goes through
// the same resolver code as production.
type credentialFixture struct {
	t       *testing.T
	db      *gorm.DB
	auth    *services.AuthService
	keys    *services.APIKeyService
	limiter *AuthRateLimiter
	clock   *throttleClock
	queries int
}

func newCredentialFixture(t *testing.T, cfg config.AuthRateLimitConfig) *credentialFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.User{}))
	f := &credentialFixture{t: t, db: db, clock: newThrottleClock()}
	// Count every SELECT, so a test can prove that a request was answered without a database lookup.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:count_queries", func(*gorm.DB) { f.queries++ }))

	f.auth = services.NewAuthService(db, config.Config{JWTSecret: "test-secret"})
	f.keys = services.NewAPIKeyService(db, f.clock.Now)
	f.limiter, err = NewAuthRateLimiter(cfg, nil, WithAuthRateLimitClock(f.clock.Now))
	require.NoError(t, err)
	return f
}

// defaultKeyBudget is a sign-in budget that never interferes with the key tests unless a test lowers it.
func defaultKeyBudget() config.AuthRateLimitConfig {
	return config.AuthRateLimitConfig{LoginRequests: 100, LoginWindowSec: 600, SessionRequests: 100, SessionWindowSec: 60,
		ScriptRequests: 100, ScriptWindowSec: 60}
}

func (f *credentialFixture) user() *models.User {
	f.t.Helper()
	u := &models.User{UUID: uuid.NewString(), Email: uuid.NewString() + "@example.com", Role: models.RoleAdmin, Enabled: true}
	require.NoError(f.t, u.SetPassword("correct-password"))
	require.NoError(f.t, f.db.Create(u).Error)
	return u
}

func (f *credentialFixture) newKey(u *models.User) string {
	f.t.Helper()
	plaintext, _, _, err := f.keys.Generate(u.ID)
	require.NoError(f.t, err)
	return plaintext
}

// router mounts the resolver's middleware on one protected route that echoes the caller it sees.
func (f *credentialFixture) router(resolver *CredentialResolver) *gin.Engine {
	r := gin.New()
	r.Use(resolver.Middleware())
	r.GET("/api/v1/proxy-hosts", func(c *gin.Context) {
		id, _ := CallerID(c)
		c.JSON(http.StatusOK, gin.H{"id": id, "kind": string(CallerCredential(c))})
	})
	return r
}

func (f *credentialFixture) resolver() *CredentialResolver {
	return NewCredentialResolver(f.auth, f.keys, f.limiter)
}

func serve(r *gin.Engine, path string, headers map[string]string, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
	req.RemoteAddr = "198.51.100.7:4000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "auth_token", Value: cookie, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func TestCredentialResolver_ValidKeyAuthenticatesAsKeyUser(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	u := f.user()
	key := f.newKey(u)

	w := serve(f.router(f.resolver()), "/api/v1/proxy-hosts", bearer(key), "")

	require.Equal(t, http.StatusOK, w.Code)
	body := decodeBody(t, w)
	assert.Equal(t, float64(u.ID), body["id"])
	assert.Equal(t, string(CredentialAPIKey), body["kind"])
}

func TestCredentialResolver_KeyRefusedWhenUserDisabledLockedOrDeleted(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())

	disabled := f.user()
	disabledKey := f.newKey(disabled)
	require.NoError(t, f.db.Model(&models.User{}).Where("id = ?", disabled.ID).Update("enabled", false).Error)

	locked := f.user()
	lockedKey := f.newKey(locked)
	until := f.clock.Now().Add(time.Hour)
	require.NoError(t, f.db.Model(&models.User{}).Where("id = ?", locked.ID).Update("locked_until", until).Error)

	deleted := f.user()
	deletedKey := f.newKey(deleted)
	require.NoError(t, f.db.Delete(&models.User{}, deleted.ID).Error)

	for name, key := range map[string]string{"disabled": disabledKey, "locked": lockedKey, "deleted": deletedKey} {
		w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")
		assert.Equal(t, http.StatusUnauthorized, w.Code, "%s user's key must not authenticate", name)
		assert.NotContains(t, w.Body.String(), key)
	}
}

func TestCredentialResolver_RegeneratedAndRevokedKeysStopWorking(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())
	u := f.user()
	old := f.newKey(u)
	fresh := f.newKey(u)

	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(old), "").Code)
	assert.Equal(t, http.StatusOK, serve(r, "/api/v1/proxy-hosts", bearer(fresh), "").Code)

	require.NoError(t, f.keys.Revoke(u.ID))
	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(fresh), "").Code)
}

func TestCredentialResolver_BadKeyChargesLoginBudgetThenReturns429WithoutLookup(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 2
	f := newCredentialFixture(t, cfg)
	r := f.router(f.resolver())
	bogus := "charon_" + strings.Repeat("A", 43)

	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(bogus), "").Code)
	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(bogus), "").Code)

	f.queries = 0
	w := serve(r, "/api/v1/proxy-hosts", bearer(bogus), "")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Zero(t, f.queries, "a spent login budget must answer 429 without a key lookup")
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
}

func TestCredentialResolver_MalformedCharonTokenIsAKeyPresentation(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 1
	f := newCredentialFixture(t, cfg)
	r := f.router(f.resolver())

	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer("charon_short"), "").Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, "/api/v1/proxy-hosts", bearer("charon_short"), "").Code)
}

func TestCredentialResolver_BadKeyWithValidCookieIsRefused(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())
	u := f.user()
	session, err := f.auth.GenerateToken(u)
	require.NoError(t, err)
	bogus := "charon_" + strings.Repeat("B", 43)

	w := serve(r, "/api/v1/proxy-hosts", bearer(bogus), session)

	assert.Equal(t, http.StatusUnauthorized, w.Code, "an invalid header credential must not fall back to the cookie")
}

func TestCredentialResolver_HeaderSessionWinsOverCookie(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())
	u := f.user()
	key := f.newKey(u)
	session, err := f.auth.GenerateToken(u)
	require.NoError(t, err)

	w := serve(r, "/api/v1/proxy-hosts", bearer(key), session)

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, string(CredentialAPIKey), decodeBody(t, w)["kind"], "the header is the credential when both are present")
}

func TestCredentialResolver_SessionTokenFromHeaderAndCookie(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())
	u := f.user()
	session, err := f.auth.GenerateToken(u)
	require.NoError(t, err)

	for name, w := range map[string]*httptest.ResponseRecorder{
		"header": serve(r, "/api/v1/proxy-hosts", bearer(session), ""),
		"cookie": serve(r, "/api/v1/proxy-hosts", nil, session),
	} {
		require.Equal(t, http.StatusOK, w.Code, name)
		assert.Equal(t, string(CredentialSession), decodeBody(t, w)["kind"], name)
	}
}

func TestCredentialResolver_KeyInCookieOrQueryIsNotACredential(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := f.router(f.resolver())
	key := f.newKey(f.user())

	cookieW := serve(r, "/api/v1/proxy-hosts", nil, key)
	assert.Equal(t, http.StatusUnauthorized, cookieW.Code, "an API key in the auth cookie must be refused")

	queryW := serve(r, "/api/v1/proxy-hosts?token="+key+"&access_token="+key, nil, "")
	assert.Equal(t, http.StatusUnauthorized, queryW.Code, "an API key in the query string must be ignored")
	assert.NotContains(t, queryW.Body.String(), key)
}

func TestCredentialResolver_KeyCheckIsChargedToItsOwnBudget(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 1
	cfg.ScriptRequests = 3
	f := newCredentialFixture(t, cfg)
	r := f.router(f.resolver())
	key := f.newKey(f.user())

	// A valid key never touches the one-token login budget, so all three requests pass.
	for i := range 3 {
		require.Equal(t, http.StatusOK, serve(r, "/api/v1/proxy-hosts", bearer(key), "").Code, "request %d", i+1)
	}
	w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "a valid key draws on the api_key budget")
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
}

func TestCredentialResolver_OptionalModeNeverChargesOrWrites(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 1
	f := newCredentialFixture(t, cfg)
	r := gin.New()
	r.Use(f.resolver().Optional())
	r.GET("/api/v1/proxy-hosts", func(c *gin.Context) {
		id, _ := CallerID(c)
		c.JSON(http.StatusOK, gin.H{"id": id, "kind": string(CallerCredential(c))})
	})
	bogus := "charon_" + strings.Repeat("C", 43)

	for range 5 {
		w := serve(r, "/api/v1/proxy-hosts", bearer(bogus), "")
		require.Equal(t, http.StatusOK, w.Code, "optional auth never answers for a bad credential")
	}
	key := f.newKey(f.user())
	w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, string(CredentialAPIKey), decodeBody(t, w)["kind"])

	// The bad attempts above must not have spent the login budget that AuthMiddleware charges later.
	strict := f.router(f.resolver())
	assert.Equal(t, http.StatusUnauthorized, serve(strict, "/api/v1/proxy-hosts", bearer(bogus), "").Code)
}

func TestCredentialResolver_NoKeyServiceRefusesKeysWithoutLookup(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	r := gin.New()
	r.Use(NewCredentialResolver(f.auth, nil, nil).Middleware())
	r.GET("/api/v1/proxy-hosts", func(c *gin.Context) { c.Status(http.StatusOK) })
	key := f.newKey(f.user())

	f.queries = 0
	w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Zero(t, f.queries)
}

func TestCredentialResolver_KeyLookupFailureIsRefusedButNotCharged(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 1
	f := newCredentialFixture(t, cfg)
	r := f.router(f.resolver())
	key := f.newKey(f.user())
	// Without the users table the lookup fails with a storage error, not ErrAPIKeyInvalid.
	require.NoError(t, f.db.Migrator().DropTable(&models.User{}))

	for range 3 {
		w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")
		assert.Equal(t, http.StatusUnauthorized, w.Code, "a storage failure is refused, never a 429: it is not a wrong key")
		assert.Contains(t, w.Body.String(), "Invalid token")
	}
}

func TestCredentialResolver_NoCredentialAnswers401(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	w := serve(f.router(f.resolver()), "/api/v1/proxy-hosts", nil, "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "Authorization header required")
}

func TestCredentialResolver_NilAuthServiceAnswers401(t *testing.T) {
	r := gin.New()
	r.Use(AuthMiddleware(nil))
	r.GET("/api/v1/proxy-hosts", func(c *gin.Context) { c.Status(http.StatusOK) })

	w := serve(r, "/api/v1/proxy-hosts", bearer("token"), "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestCallerCredential_RoundTripAndUnset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	assert.Equal(t, CredentialKind(""), CallerCredential(c))

	SetCallerCredential(c, CredentialAPIKey)
	assert.Equal(t, CredentialAPIKey, CallerCredential(c))
}

func TestCredentialRouteClass_UnclassifiedRoutesAreSessionOnly(t *testing.T) {
	assert.Equal(t, CredentialSessionOnly, CredentialRouteClass(http.MethodGet, "/api/v1/not-registered"))
	assert.Equal(t, CredentialSessionOnly, CredentialRouteClass(http.MethodPatch, "/api/v1/proxy-hosts"),
		"a method that is not in the table is session-only")
	assert.Equal(t, CredentialAPIKeyOK, CredentialRouteClass(http.MethodGet, "/api/v1/proxy-hosts"))
}

func TestCredentialRouteClasses_ReturnsCopy(t *testing.T) {
	classes := CredentialRouteClasses()
	classes["GET /api/v1/proxy-hosts"] = CredentialSessionOnly
	assert.Equal(t, CredentialAPIKeyOK, CredentialRouteClass(http.MethodGet, "/api/v1/proxy-hosts"))
}

func TestEnforceCredentialPolicy_RefusesKeysOnSessionOnlyRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	setCredential := func(kind CredentialKind) gin.HandlerFunc {
		return func(c *gin.Context) {
			SetCaller(c, 7, string(models.RoleAdmin))
			SetCallerCredential(c, kind)
			c.Next()
		}
	}
	r.POST("/api/v1/user/api-key", setCredential(CredentialAPIKey), EnforceCredentialPolicy(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/v1/proxy-hosts", setCredential(CredentialAPIKey), EnforceCredentialPolicy(), func(c *gin.Context) { c.Status(http.StatusOK) })

	refused := httptest.NewRecorder()
	r.ServeHTTP(refused, httptest.NewRequest(http.MethodPost, "/api/v1/user/api-key", http.NoBody))
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.JSONEq(t, `{"error":"This action requires signing in with a password","error_code":"session_required"}`, refused.Body.String())

	allowed := httptest.NewRecorder()
	r.ServeHTTP(allowed, httptest.NewRequest(http.MethodGet, "/api/v1/proxy-hosts", http.NoBody))
	assert.Equal(t, http.StatusOK, allowed.Code)
}

func TestEnforceCredentialPolicy_SessionAndUnsetPass(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/v1/user/api-key", func(c *gin.Context) {
		SetCallerCredential(c, CredentialSession)
		c.Next()
	}, EnforceCredentialPolicy(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/api/v1/user/profile", EnforceCredentialPolicy(), func(c *gin.Context) { c.Status(http.StatusOK) })

	assert.Equal(t, http.StatusOK, serveMethod(r, http.MethodPost, "/api/v1/user/api-key").Code)
	assert.Equal(t, http.StatusOK, serveMethod(r, http.MethodPost, "/api/v1/user/profile").Code,
		"emergency and unauthenticated callers are not keys and are not refused here")
}

func serveMethod(r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader("")))
	return w
}

// sharedRouter mounts Optional on the api group and the strict middleware on the protected subgroup, the way routes.go
// does, so one request runs both resolutions.
func (f *credentialFixture) sharedRouter(resolver *CredentialResolver) *gin.Engine {
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(resolver.Optional())
	protected := api.Group("/")
	protected.Use(resolver.Middleware())
	protected.GET("/proxy-hosts", func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func TestCredentialResolver_ValidKeyIsLookedUpOnceAndChargedOncePerRequest(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.ScriptRequests = 2
	f := newCredentialFixture(t, cfg)
	r := f.sharedRouter(f.resolver())
	key := f.newKey(f.user())

	for i := range 2 {
		f.queries = 0
		w := serve(r, "/api/v1/proxy-hosts", bearer(key), "")
		require.Equal(t, http.StatusOK, w.Code, "request %d", i+1)
		assert.Equal(t, 1, f.queries, "one key lookup per request, shared by Optional and the strict check")
	}
	// Two requests spend the two-token budget exactly; a double charge would refuse the second one.
	assert.Equal(t, http.StatusTooManyRequests, serve(r, "/api/v1/proxy-hosts", bearer(key), "").Code)
}

func TestCredentialResolver_BadKeyIsLookedUpOnceAndChargedOncePerRequest(t *testing.T) {
	cfg := defaultKeyBudget()
	cfg.LoginRequests = 2
	f := newCredentialFixture(t, cfg)
	r := f.sharedRouter(f.resolver())
	bogus := "charon_" + strings.Repeat("D", 43)

	f.queries = 0
	require.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(bogus), "").Code)
	assert.Equal(t, 1, f.queries, "one lookup for the wrong key, shared by Optional and the strict check")

	// Two login tokens and one charge per request: the second wrong key still gets 401, the third is 429.
	assert.Equal(t, http.StatusUnauthorized, serve(r, "/api/v1/proxy-hosts", bearer(bogus), "").Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, "/api/v1/proxy-hosts", bearer(bogus), "").Code)
}

func TestCredentialResolver_NilLimiterRefusesKeysWithoutPanicOrLookup(t *testing.T) {
	f := newCredentialFixture(t, defaultKeyBudget())
	key := f.newKey(f.user())

	strict := gin.New()
	strict.Use(NewCredentialResolver(f.auth, f.keys, nil).Middleware())
	strict.GET("/api/v1/proxy-hosts", func(c *gin.Context) { c.Status(http.StatusOK) })
	f.queries = 0
	assert.Equal(t, http.StatusUnauthorized, serve(strict, "/api/v1/proxy-hosts", bearer(key), "").Code)
	assert.Zero(t, f.queries, "a resolver without a limiter must not look keys up")

	optional := gin.New()
	optional.Use(NewCredentialResolver(f.auth, f.keys, nil).Optional())
	optional.GET("/api/v1/proxy-hosts", func(c *gin.Context) {
		_, has := CallerID(c)
		c.JSON(http.StatusOK, gin.H{"authenticated": has})
	})
	w := serve(optional, "/api/v1/proxy-hosts", bearer(key), "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, false, decodeBody(t, w)["authenticated"])
}

func TestRefuseAPIKeyCaller_RefusesOnlyKeyCallers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name        string
		credential  CredentialKind
		wantRefused bool
	}{
		{name: "api key", credential: CredentialAPIKey, wantRefused: true},
		{name: "session", credential: CredentialSession, wantRefused: false},
		{name: "unauthenticated", credential: "", wantRefused: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var refused bool
			r := gin.New()
			r.GET("/x", func(c *gin.Context) {
				if tc.credential != "" {
					SetCallerCredential(c, tc.credential)
				}
				refused = RefuseAPIKeyCaller(c)
				if !refused {
					c.Status(http.StatusOK)
				}
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", http.NoBody))

			assert.Equal(t, tc.wantRefused, refused)
			if tc.wantRefused {
				assert.Equal(t, http.StatusForbidden, w.Code)
				assert.Contains(t, w.Body.String(), `"error_code":"session_required"`)
			} else {
				assert.Equal(t, http.StatusOK, w.Code)
			}
		})
	}
}
