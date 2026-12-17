package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
)

const (
	testPublicURL    = "https://charon.example.com"
	testClientAddr   = "203.0.113.20"
	testLoopbackPeer = "127.0.0.1:40000"
	// testCookieDomain is the sign-in gateway cookie domain the fixture stores. Tokens minted for the fixture carry it.
	testCookieDomain = "example.com"
)

// stubVerifyCharger replaces the sign-in throttle in Verify tests. It records calls and answers allow.
type stubVerifyCharger struct {
	allow bool
	calls int
}

func (s *stubVerifyCharger) ChargeFailedVerify(c *gin.Context) bool {
	s.calls++
	if !s.allow {
		c.AbortWithStatus(http.StatusTooManyRequests)
	}
	return s.allow
}

// gatewayFixture serves Verify behind the self-hop middleware, the way Charon's own proxy reaches it.
type gatewayFixture struct {
	t       testing.TB
	handler *AuthHandler
	db      *gorm.DB
	secret  *selfhop.Secret
	router  *gin.Engine
}

func newGatewayFixture(t testing.TB) *gatewayFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	handler, db := setupAuthHandlerWithDB(t)
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.ProxyHost{}))
	secret, err := selfhop.NewSecret()
	require.NoError(t, err)

	r := gin.New()
	require.NoError(t, r.SetTrustedProxies(nil))
	r.Use(middleware.SelfHop(secret, selfhop.InstanceID("test-instance"), security.TrustedProxyMatcher{}))
	handler.SetForwardAuth(services.NewForwardAuthService(db))
	require.NoError(t, db.Create(&models.Setting{Key: services.ForwardAuthCookieDomainKey, Value: testCookieDomain, Category: "security", Type: "string"}).Error)
	r.GET("/verify", handler.Verify)
	r.HEAD("/verify", handler.Verify)
	r.POST("/verify", handler.Verify)
	return &gatewayFixture{t: t, handler: handler, db: db, secret: secret, router: r}
}

// withPublicURL stores app.public_url, which the sign-in redirect is built from.
func (g *gatewayFixture) withPublicURL(value string) {
	g.t.Helper()
	require.NoError(g.t, g.db.Create(&models.Setting{Key: utils.PublicURLSettingKey, Value: value, Category: "general", Type: "string"}).Error)
}

// hopHeaders are the headers Caddy's forward-auth sub-request carries for a request to app.example.com.
func (g *gatewayFixture) hopHeaders(extra map[string]string) map[string]string {
	headers := map[string]string{
		selfhop.HeaderSecret: g.secret.Reveal(),
		selfhop.HeaderClient: testClientAddr,
		"X-Forwarded-Proto":  "https",
		"X-Forwarded-Host":   "app.example.com",
		"X-Forwarded-Uri":    "/dashboard?x=1",
		"X-Forwarded-Method": http.MethodGet,
		selfhop.HeaderPeer:   "198.51.100.7",
	}
	for k, v := range extra {
		headers[k] = v
	}
	return headers
}

// gatewayRequest is one request to Verify. The peer is the TCP peer address.
type gatewayRequest struct {
	method  string
	peer    string
	headers map[string]string
	cookies []*http.Cookie
}

func (g *gatewayFixture) hop(method string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return g.send(gatewayRequest{method: method, peer: testLoopbackPeer, headers: g.hopHeaders(headers), cookies: cookies})
}

func (g *gatewayFixture) direct(method string, headers map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	return g.send(gatewayRequest{method: method, peer: testLoopbackPeer, headers: headers, cookies: cookies})
}

func (g *gatewayFixture) send(in gatewayRequest) *httptest.ResponseRecorder {
	g.t.Helper()
	req := httptest.NewRequest(in.method, "/verify", http.NoBody)
	req.RemoteAddr = in.peer
	for k, v := range in.headers {
		req.Header.Set(k, v)
	}
	for _, ck := range in.cookies {
		req.AddCookie(ck)
	}
	w := httptest.NewRecorder()
	g.router.ServeHTTP(w, req)
	return w
}

func forwardCookie(token string) *http.Cookie {
	// Request-side cookie: browsers never send attributes back, so the flags below only keep scanners quiet.
	return &http.Cookie{Name: forwardauth.CookieName, Value: token, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}

func sessionCookie(token string) *http.Cookie {
	return &http.Cookie{Name: "auth_token", Value: token, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode}
}

func seedForwardAuthUser(t testing.TB, db *gorm.DB, mode models.PermissionMode, permitted ...*models.ProxyHost) *models.User {
	t.Helper()
	user := &models.User{
		UUID: uuid.NewString(), Email: uuid.NewString() + "@example.com", Name: "U",
		Role: models.RoleUser, Enabled: true, PermissionMode: mode,
	}
	require.NoError(t, user.SetPassword("password123"))
	for _, h := range permitted {
		user.PermittedHosts = append(user.PermittedHosts, *h)
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func seedForwardAuthHost(t testing.TB, db *gorm.DB, domains string, forwardAuth bool) *models.ProxyHost {
	t.Helper()
	h := &models.ProxyHost{UUID: uuid.NewString(), Name: domains, DomainNames: domains, ForwardAuthEnabled: forwardAuth, Enabled: true}
	require.NoError(t, db.Create(h).Error)
	return h
}

func TestForwardAuth_HostComesOnlyFromVerifiedHop(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "example.com", true)
	seedForwardAuthHost(t, g.db, "open.test", false)
	seedForwardAuthHost(t, g.db, "*.wild.test", true)
	seedForwardAuthHost(t, g.db, "multi.test, second.test:8443", false)

	denied := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
	allowed := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	deniedCookie := forwardCookie(mustForwardToken(t, g.handler, denied))
	allowedCookie := forwardCookie(mustForwardToken(t, g.handler, allowed))

	tests := []struct {
		name    string
		headers map[string]string
		cookie  *http.Cookie
		want    int
	}{
		{"permitted user, exact host", map[string]string{"X-Forwarded-Host": "example.com"}, allowedCookie, http.StatusOK},
		{"denied user, exact host", map[string]string{"X-Forwarded-Host": "example.com"}, deniedCookie, http.StatusForbidden},
		{"denied user, host with port and case", map[string]string{"X-Forwarded-Host": "EXAMPLE.com:443"}, deniedCookie, http.StatusForbidden},
		{"near miss prefix is a different host", map[string]string{"X-Forwarded-Host": "notexample.com"}, deniedCookie, http.StatusForbidden},
		{"near miss subdomain is a different host", map[string]string{"X-Forwarded-Host": "a.example.com"}, deniedCookie, http.StatusForbidden},
		{"percent is rejected", map[string]string{"X-Forwarded-Host": "%"}, allowedCookie, http.StatusForbidden},
		{"underscore matches nothing", map[string]string{"X-Forwarded-Host": "_"}, allowedCookie, http.StatusForbidden},
		{"wildcard character is rejected", map[string]string{"X-Forwarded-Host": "*.wild.test"}, allowedCookie, http.StatusForbidden},
		{"unknown host", map[string]string{"X-Forwarded-Host": "unknown.test"}, allowedCookie, http.StatusForbidden},
		{"host without forward auth allows any signed-in user", map[string]string{"X-Forwarded-Host": "open.test"}, deniedCookie, http.StatusOK},
		{"stored list, first entry", map[string]string{"X-Forwarded-Host": "multi.test"}, deniedCookie, http.StatusOK},
		{"stored list, entry with port", map[string]string{"X-Forwarded-Host": "second.test"}, deniedCookie, http.StatusOK},
		{"wildcard covers one label and enforces", map[string]string{"X-Forwarded-Host": "a.wild.test"}, deniedCookie, http.StatusForbidden},
		{"wildcard does not cover two labels", map[string]string{"X-Forwarded-Host": "a.b.wild.test"}, deniedCookie, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := g.hop(http.MethodGet, tt.headers, tt.cookie)
			assert.Equal(t, tt.want, w.Code)
			if tt.want == http.StatusOK {
				assert.NotEmpty(t, w.Header().Get("X-Forwarded-User"))
			} else {
				assert.Empty(t, w.Header().Get("X-Forwarded-User"))
			}
		})
	}
}

func TestForwardAuth_SpoofedHostIgnoredWithoutVerifiedHop(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "open.test", false)
	protected := seedForwardAuthHost(t, g.db, "example.com", true)
	denied := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, denied))
	allowed := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	allowedCookie := forwardCookie(mustForwardToken(t, g.handler, allowed))

	spoofed := map[string]string{"X-Forwarded-Host": "open.test", "X-Original-Host": "open.test"}

	t.Run("direct loopback request with spoofed host headers is refused", func(t *testing.T) {
		assert.Equal(t, http.StatusForbidden, g.direct(http.MethodGet, spoofed, cookie).Code)
	})
	t.Run("forged host headers cannot reach a protected host", func(t *testing.T) {
		w := g.direct(http.MethodGet, map[string]string{"X-Forwarded-Host": "example.com"}, allowedCookie)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Empty(t, w.Header().Get("X-Forwarded-User"))
	})
	t.Run("wrong secret is not a verified hop", func(t *testing.T) {
		w := g.send(gatewayRequest{method: http.MethodGet, peer: testLoopbackPeer, cookies: []*http.Cookie{cookie},
			headers: map[string]string{selfhop.HeaderSecret: "not-the-secret-0000000000000000000000", selfhop.HeaderClient: testClientAddr, "X-Forwarded-Host": "open.test"}})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
	t.Run("valid secret from a non-loopback peer is not a verified hop", func(t *testing.T) {
		w := g.send(gatewayRequest{method: http.MethodGet, peer: "203.0.113.9:443", cookies: []*http.Cookie{cookie},
			headers: g.hopHeaders(map[string]string{"X-Forwarded-Host": "open.test"})})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
}

func TestForwardAuth_CookieIsTheOnlyCredential(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	protected := seedForwardAuthHost(t, g.db, "example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll, protected)
	fwdToken := mustForwardToken(t, g.handler, user)
	sessToken, err := g.handler.authService.GenerateToken(user)
	require.NoError(t, err)
	hostHeader := map[string]string{"X-Forwarded-Host": "example.com"}

	t.Run("bearer forward-auth token is ignored", func(t *testing.T) {
		w := g.hop(http.MethodGet, merge(hostHeader, map[string]string{"Authorization": "Bearer " + fwdToken}))
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Empty(t, w.Header().Get("X-Forwarded-User"))
	})
	t.Run("bearer session token is ignored", func(t *testing.T) {
		w := g.hop(http.MethodGet, merge(hostHeader, map[string]string{"Authorization": "Bearer " + sessToken}))
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
	t.Run("management session cookie is not a gateway credential", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, hostHeader, sessionCookie(sessToken)).Code)
	})
	t.Run("session token in the gateway cookie is rejected", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, hostHeader, forwardCookie(sessToken)).Code)
	})
	t.Run("forward-auth token in the management cookie is rejected", func(t *testing.T) {
		assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, hostHeader, sessionCookie(fwdToken)).Code)
	})
	t.Run("bearer header does not override a denied gateway cookie", func(t *testing.T) {
		other := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
		w := g.hop(http.MethodGet, merge(hostHeader, map[string]string{"Authorization": "Bearer " + mustForwardToken(t, g.handler, user)}),
			forwardCookie(mustForwardToken(t, g.handler, other)))
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
}

func TestForwardAuth_MissingOrInvalidSessionRedirectsBrowsers(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	g.withPublicURL(testPublicURL)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	wantRD := "https://app.example.com/dashboard?x=1"
	wantLocation := testPublicURL + "/login?rd=" + url.QueryEscape(wantRD)
	html := map[string]string{"Accept": "text/html,application/xhtml+xml"}

	t.Run("browser navigation without a session redirects to sign-in", func(t *testing.T) {
		w := g.hop(http.MethodGet, html)
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, wantLocation, w.Header().Get("Location"))
	})
	t.Run("HEAD navigation redirects too", func(t *testing.T) {
		w := g.hop(http.MethodHead, html)
		assert.Equal(t, http.StatusFound, w.Code)
	})
	t.Run("invalid gateway cookie redirects browsers", func(t *testing.T) {
		w := g.hop(http.MethodGet, html, forwardCookie("garbage"))
		assert.Equal(t, http.StatusFound, w.Code)
	})
	t.Run("POST navigation gets 401 with no redirect", func(t *testing.T) {
		w := g.hop(http.MethodPost, html)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Empty(t, w.Header().Get("Location"))
	})
	t.Run("non-HTML request gets 401 with no redirect", func(t *testing.T) {
		w := g.hop(http.MethodGet, map[string]string{"Accept": "application/json"})
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Empty(t, w.Header().Get("Location"))
	})
	t.Run("missing original URI redirects to the root of the host", func(t *testing.T) {
		w := g.hop(http.MethodGet, merge(html, map[string]string{"X-Forwarded-Uri": ""}))
		assert.Equal(t, testPublicURL+"/login?rd="+url.QueryEscape("https://app.example.com/"), w.Header().Get("Location"))
	})
	t.Run("a valid session never redirects", func(t *testing.T) {
		w := g.hop(http.MethodGet, html, forwardCookie(mustForwardToken(t, g.handler, user)))
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

func TestForwardAuth_NoPublicURLFailsClosedWith401(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	w := g.hop(http.MethodGet, map[string]string{"Accept": "text/html"})
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Empty(t, w.Header().Get("Location"))
}

func TestForwardAuth_ForbiddenIsHTMLForBrowsersAndJSONOtherwise(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "example.com", true)
	denied := seedForwardAuthUser(t, g.db, models.PermissionModeDenyAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, denied))
	host := map[string]string{"X-Forwarded-Host": "example.com"}

	browser := g.hop(http.MethodGet, merge(host, map[string]string{"Accept": "text/html"}), cookie)
	assert.Equal(t, http.StatusForbidden, browser.Code)
	assert.True(t, strings.HasPrefix(browser.Header().Get("Content-Type"), "text/html"), browser.Header().Get("Content-Type"))

	api := g.hop(http.MethodGet, merge(host, map[string]string{"Accept": "application/json"}), cookie)
	assert.Equal(t, http.StatusForbidden, api.Code)
	assert.True(t, strings.HasPrefix(api.Header().Get("Content-Type"), "application/json"), api.Header().Get("Content-Type"))

	refused := g.direct(http.MethodGet, host, cookie)
	assert.Equal(t, http.StatusForbidden, refused.Code)
	assert.True(t, strings.HasPrefix(refused.Header().Get("Content-Type"), "application/json"), refused.Header().Get("Content-Type"))
}

func TestForwardAuth_IdentityHeadersComeFromCharonAnswer(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "app.example.com", false)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	user.Role = models.RoleAdmin
	user.Name = "Ada Admin"
	require.NoError(t, g.db.Save(user).Error)

	w := g.hop(http.MethodGet, nil, forwardCookie(mustForwardToken(t, g.handler, user)))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, user.Email, w.Header().Get("X-Forwarded-User"))
	assert.Equal(t, "admin", w.Header().Get("X-Forwarded-Groups"))
	assert.Equal(t, "Ada Admin", w.Header().Get("X-Forwarded-Name"))
}

func TestForwardAuth_InvalidCookieIsChargedBeforeAnyRedirect(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	g.withPublicURL(testPublicURL)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	html := map[string]string{"Accept": "text/html"}

	t.Run("invalid cookie is charged and still redirects while budget remains", func(t *testing.T) {
		charger := &stubVerifyCharger{allow: true}
		g.handler.SetVerifyFailureCharger(charger)
		w := g.hop(http.MethodGet, html, forwardCookie("bogus"))
		assert.Equal(t, http.StatusFound, w.Code)
		assert.Equal(t, 1, charger.calls)
	})
	t.Run("invalid cookie past the budget gets 429 and no identity", func(t *testing.T) {
		charger := &stubVerifyCharger{allow: false}
		g.handler.SetVerifyFailureCharger(charger)
		w := g.hop(http.MethodGet, html, forwardCookie("bogus"))
		assert.Equal(t, http.StatusTooManyRequests, w.Code)
		assert.Empty(t, w.Header().Get("Location"))
		assert.Empty(t, w.Header().Get("X-Forwarded-User"))
	})
	t.Run("missing cookie is never charged", func(t *testing.T) {
		charger := &stubVerifyCharger{allow: false}
		g.handler.SetVerifyFailureCharger(charger)
		assert.Equal(t, http.StatusFound, g.hop(http.MethodGet, html).Code)
		assert.Equal(t, 0, charger.calls)
	})
	t.Run("valid cookie is never charged", func(t *testing.T) {
		charger := &stubVerifyCharger{allow: false}
		g.handler.SetVerifyFailureCharger(charger)
		assert.Equal(t, http.StatusOK, g.hop(http.MethodGet, nil, forwardCookie(mustForwardToken(t, g.handler, user))).Code)
		assert.Equal(t, 0, charger.calls)
	})
	g.handler.SetVerifyFailureCharger(nil)
}

func TestForwardAuth_DisabledAndRevokedSessionsAreRefused(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.db.Model(&models.User{}).Where("id = ?", user.ID).Update("enabled", false).Error)
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, cookie).Code, "disabled account")

	require.NoError(t, g.db.Model(&models.User{}).Where("id = ?", user.ID).Updates(map[string]any{"enabled": true}).Error)
	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)
	require.NoError(t, g.handler.authService.InvalidateSessions(user.ID))
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, cookie).Code, "session version bumped")
}

func TestForwardAuth_LookupFailuresDeny(t *testing.T) {
	t.Parallel()

	t.Run("no database", func(t *testing.T) {
		t.Parallel()
		g := newGatewayFixture(t)
		seedForwardAuthHost(t, g.db, "open.test", false)
		cookie := forwardCookie(mustForwardToken(t, g.handler, seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)))
		g.handler.db = nil
		w := g.hop(http.MethodGet, map[string]string{"X-Forwarded-Host": "open.test"}, cookie)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Empty(t, w.Header().Get("X-Forwarded-User"))
	})
	t.Run("host lookup fails", func(t *testing.T) {
		t.Parallel()
		g := newGatewayFixture(t)
		seedForwardAuthHost(t, g.db, "open.test", false)
		cookie := forwardCookie(mustForwardToken(t, g.handler, seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)))
		require.NoError(t, g.db.Migrator().DropTable(&models.ProxyHost{}))
		w := g.hop(http.MethodGet, map[string]string{"X-Forwarded-Host": "open.test"}, cookie)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Empty(t, w.Header().Get("X-Forwarded-User"))
	})
	t.Run("permission load fails", func(t *testing.T) {
		t.Parallel()
		g := newGatewayFixture(t)
		seedForwardAuthHost(t, g.db, "app.test", true)
		cookie := forwardCookie(mustForwardToken(t, g.handler, seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)))
		require.NoError(t, g.db.Exec("DROP TABLE IF EXISTS user_permitted_hosts").Error)
		w := g.hop(http.MethodGet, map[string]string{"X-Forwarded-Host": "app.test"}, cookie)
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
}

// mustForwardToken issues a gateway token for user.
func mustForwardToken(t testing.TB, handler *AuthHandler, user *models.User) string {
	t.Helper()
	token, err := handler.authService.GenerateForwardAuthToken(user, testCookieDomain)
	require.NoError(t, err)
	return token
}

// merge returns a copy of base with extra applied on top.
func merge(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func TestForwardAuth_TokenFromAnotherCookieDomainIsRefused(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}
	current := forwardCookie(mustForwardToken(t, g.handler, user))

	otherDomain, err := g.handler.authService.GenerateForwardAuthToken(user, "old.example")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, forwardCookie(otherDomain)).Code,
		"a token issued under another cookie domain is refused")

	noDomain, err := g.handler.authService.GenerateForwardAuthToken(user, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, forwardCookie(noDomain)).Code,
		"a token without the cookie domain claim is refused")

	assert.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, current).Code, "a token for the configured domain passes")
}

func TestForwardAuth_CookieDomainChangeEndsCachedSessions(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}

	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code, "the decision is cached")
	require.NoError(t, g.db.Model(&models.Setting{}).Where("key = ?", services.ForwardAuthCookieDomainKey).
		Update("value", "other.test").Error)
	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, cookie).Code,
		"the cookie domain change ends the session before the cache TTL")
}

func TestAuthHandler_TokenMatchesCookieDomain_WithoutServiceRefuses(t *testing.T) {
	t.Parallel()
	assert.False(t, (&AuthHandler{}).tokenMatchesCookieDomain(&services.Claims{CookieDomain: testCookieDomain}))
}
