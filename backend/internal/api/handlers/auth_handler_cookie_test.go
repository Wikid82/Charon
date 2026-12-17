package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/security"
)

func TestSetCookie_DefaultOptionsMatchSetSecureCookie(t *testing.T) {
	for _, target := range []string{"https://example.com/login", "http://example.com/login", "http://192.168.1.10/login"} {
		t.Run(target, func(t *testing.T) {
			legacy := httptest.NewRecorder()
			lctx, _ := gin.CreateTestContext(legacy)
			lctx.Request = httptest.NewRequest(http.MethodPost, target, http.NoBody)
			setSecureCookie(lctx, "auth_token", "abc", 3600, security.TrustedProxyMatcher{})

			generic := httptest.NewRecorder()
			gctx, _ := gin.CreateTestContext(generic)
			gctx.Request = httptest.NewRequest(http.MethodPost, target, http.NoBody)
			setCookie(gctx, "auth_token", "abc", 3600, cookieOptions{}, security.TrustedProxyMatcher{})

			assert.Equal(t, legacy.Header().Values("Set-Cookie"), generic.Header().Values("Set-Cookie"))
		})
	}
}

func TestSetCookie_CustomNameDomainAndSameSite(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "https://app.example.com/", http.NoBody)

	setCookie(ctx, "charon_fwd_auth", "tok", 60, cookieOptions{Domain: "example.com", SameSite: http.SameSiteLaxMode}, security.TrustedProxyMatcher{})

	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 1)
	c := cookies[0]
	assert.Equal(t, "charon_fwd_auth", c.Name)
	assert.Equal(t, "tok", c.Value)
	assert.Equal(t, "example.com", c.Domain)
	assert.Equal(t, "/", c.Path)
	assert.True(t, c.HttpOnly)
	assert.True(t, c.Secure)
	assert.Equal(t, http.SameSiteLaxMode, c.SameSite)
}

func TestSetCookie_LocalHTTPStaysInsecureForCustomCookie(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10/", http.NoBody)
	req.RemoteAddr = "192.168.1.10:9999" // local peer, so the local-HTTP rule applies
	ctx.Request = req

	setCookie(ctx, "charon_fwd_auth", "tok", 60, cookieOptions{Domain: "example.com", SameSite: http.SameSiteLaxMode}, security.TrustedProxyMatcher{})

	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.False(t, cookies[0].Secure, "the existing local-HTTP rule applies to every auth cookie")
	assert.Equal(t, http.SameSiteLaxMode, cookies[0].SameSite)
}

func TestSetCookie_ExplicitSameSiteOverridesRequestDerivedDefault(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "https://example.com/", http.NoBody)

	setCookie(ctx, "auth_token", "abc", 60, cookieOptions{SameSite: http.SameSiteNoneMode}, security.TrustedProxyMatcher{})

	cookies := recorder.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, http.SameSiteNoneMode, cookies[0].SameSite)
}
