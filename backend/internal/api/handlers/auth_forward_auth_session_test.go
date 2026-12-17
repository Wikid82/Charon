package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/forwardauth"
	"github.com/styxworks/charon/backend/internal/services"
)

// readyGateway configures the sign-in gateway so that it is ready: a cookie domain covering the public URL and an
// enabled gateway host app.example.com.
func readyGateway(t *testing.T, g *gatewayFixture) {
	t.Helper()
	require.NoError(t, g.db.AutoMigrate(&models.Location{}, &models.SecurityAudit{}))
	g.withPublicURL(testPublicURL)
	svc := services.NewForwardAuthService(g.db)
	svc.SetDeployment(true, "8080")
	_, err := svc.SetCookieDomain("example.com")
	require.NoError(t, err)
	seedForwardAuthHost(t, g.db, "app.example.com", true)
	g.handler.SetForwardAuth(svc)
}

// sessionRouter serves the session endpoint as the authenticated route does, with the caller id preset.
func sessionRouter(handler *AuthHandler, userID uint) *gin.Engine {
	r := gin.New()
	r.POST("/session", func(c *gin.Context) {
		c.Set(middleware.UserIDKey, userID)
		handler.ForwardAuthSession(c)
	})
	return r
}

func postSession(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/session", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestForwardAuthSession_NotReadyIsRefused(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)

	w := postSession(t, sessionRouter(g.handler, user.ID), "")
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "forward_auth_not_configured", decodeErrorCode(t, w))
	assert.Empty(t, w.Result().Cookies())
}

func TestForwardAuthSession_SetsGatewayCookieAndReturnsRedirect(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	readyGateway(t, g)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)

	w := postSession(t, sessionRouter(g.handler, user.ID), `{"rd":"https://app.example.com/path?x=1"}`)
	require.Equal(t, http.StatusOK, w.Code)
	var body struct {
		Redirect *string `json:"redirect"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotNil(t, body.Redirect)
	assert.Equal(t, "https://app.example.com/path?x=1", *body.Redirect)

	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	ck := cookies[0]
	assert.Equal(t, forwardauth.CookieName, ck.Name)
	assert.Equal(t, "example.com", ck.Domain)
	assert.Equal(t, "/", ck.Path)
	assert.True(t, ck.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, ck.SameSite)
	assert.Equal(t, 24*60*60, ck.MaxAge)

	// The cookie is a gateway token, so it passes the gateway and never the management API.
	_, _, err := g.handler.authService.AuthenticateForwardAuthToken(ck.Value)
	assert.NoError(t, err)
	_, err = g.handler.authService.ValidateToken(ck.Value)
	assert.Error(t, err)
}

func TestForwardAuthSession_ForeignReturnURLIsIgnored(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	readyGateway(t, g)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)

	for name, body := range map[string]string{
		"other domain":   `{"rd":"https://evil.example.org/"}`,
		"userinfo trick": `{"rd":"https://app.example.com@evil.example.org/"}`,
		"empty rd":       `{"rd":""}`,
		"no body":        ``,
	} {
		t.Run(name, func(t *testing.T) {
			w := postSession(t, sessionRouter(g.handler, user.ID), body)
			require.Equal(t, http.StatusOK, w.Code)
			assert.JSONEq(t, `{"redirect":null}`, w.Body.String())
			assert.Len(t, w.Result().Cookies(), 1, "the gateway cookie is still issued")
		})
	}
}

func TestForwardAuthSession_RejectsMalformedBody(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	readyGateway(t, g)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)

	w := postSession(t, sessionRouter(g.handler, user.ID), `{"rd":`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, w.Result().Cookies())
}

func TestForwardAuthSession_UnknownUserIsNotFound(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	readyGateway(t, g)

	w := postSession(t, sessionRouter(g.handler, 987654), "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Empty(t, w.Result().Cookies())
}

func TestForwardAuthSession_RequiresSignedInCaller(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	r := gin.New()
	r.POST("/session", g.handler.ForwardAuthSession)

	w := postSession(t, r, "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestAuthHandler_LogoutClearsGatewayCookieAndSession(t *testing.T) {
	t.Parallel()
	g := newGatewayFixture(t)
	readyGateway(t, g)
	user := seedForwardAuthUser(t, g.db, models.PermissionModeAllowAll)
	cookie := forwardCookie(mustForwardToken(t, g.handler, user))
	host := map[string]string{"X-Forwarded-Host": "app.example.com"}
	require.Equal(t, http.StatusOK, g.hop(http.MethodGet, host, cookie).Code)

	r := gin.New()
	r.POST("/logout", func(c *gin.Context) {
		c.Set(middleware.UserIDKey, user.ID)
		g.handler.Logout(c)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/logout", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)

	var gateway *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == forwardauth.CookieName {
			gateway = ck
		}
	}
	require.NotNil(t, gateway, "logout must clear the gateway cookie")
	assert.Empty(t, gateway.Value)
	assert.Equal(t, -1, gateway.MaxAge)
	assert.Equal(t, "example.com", gateway.Domain)

	assert.Equal(t, http.StatusUnauthorized, g.hop(http.MethodGet, host, cookie).Code, "the old gateway token is dead after logout")
}

func TestAuthHandler_LogoutWithoutGatewayClearsHostOnlyCookie(t *testing.T) {
	t.Parallel()
	handler, _ := setupAuthHandlerWithDB(t)
	r := gin.New()
	r.POST("/logout", handler.Logout)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/logout", http.NoBody))
	require.Equal(t, http.StatusOK, w.Code)

	var gateway *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == forwardauth.CookieName {
			gateway = ck
		}
	}
	require.NotNil(t, gateway)
	assert.Empty(t, gateway.Domain)
	assert.Equal(t, -1, gateway.MaxAge)
}

// decodeErrorCode returns the error_code field of a JSON error body.
func decodeErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		ErrorCode string `json:"error_code"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.ErrorCode
}
