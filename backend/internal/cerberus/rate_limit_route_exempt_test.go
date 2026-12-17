package cerberus

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/api/middleware"
)

// newRouteExemptRouter serves GET and POST on each path through the Cerberus limiter with the given exemptions.
// Routes are registered by template, so the limiter sees the same ctx.FullPath() that gin gives a real route.
func newRouteExemptRouter(cerb *Cerberus, pre []gin.HandlerFunc, exempt []RouteKey, paths ...string) *gin.Engine {
	r := gin.New()
	r.Use(pre...)
	r.Use(cerb.RateLimitMiddleware(exempt...))
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	for _, p := range paths {
		r.GET(p, ok)
		r.POST(p, ok)
	}
	return r
}

func TestCerberusRateLimitMiddleware_ExemptRouteIsNotCounted(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodPost, Path: "/api/v1/auth/login"}}
	r := newRouteExemptRouter(cerb, nil, exempt, "/api/v1/auth/login")

	for i := 0; i < 3; i++ {
		assert.Equal(t, http.StatusOK, serve(r, http.MethodPost, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
	}
}

func TestCerberusRateLimitMiddleware_ExemptRouteMatchesMethodExactly(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodPost, Path: "/api/v1/auth/login"}}
	r := newRouteExemptRouter(cerb, nil, exempt, "/api/v1/auth/login")

	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodGet, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
}

func TestCerberusRateLimitMiddleware_ExemptRouteMatchesPathExactly(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodPost, Path: "/api/v1/auth/login"}}
	r := newRouteExemptRouter(cerb, nil, exempt, "/api/v1/auth/login/extra", "/api/v1/auth")

	for i, p := range []string{"/api/v1/auth/login/extra", "/api/v1/auth"} {
		addr := fmt.Sprintf("10.0.0.%d:1234", i+2)
		assert.Equal(t, http.StatusOK, serve(r, http.MethodPost, p, addr, nil).Code, p)
		assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodPost, p, addr, nil).Code, p)
	}
}

func TestCerberusRateLimitMiddleware_ExemptRouteNotMatchedWithoutTemplate(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodPost, Path: "/api/v1/auth/login"}}
	// A request that matches no route has an empty FullPath, so it can never match an exemption.
	r := newRouteExemptRouter(cerb, nil, exempt)

	assert.Equal(t, http.StatusNotFound, serve(r, http.MethodPost, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodPost, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
}

func TestCerberusRateLimitMiddleware_ExemptRouteLimitedForAPIKey(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodGet, Path: "/api/v1/auth/me"}}
	pre := []gin.HandlerFunc{setAdminCredential(middleware.CredentialAPIKey)}
	r := newRouteExemptRouter(cerb, pre, exempt, "/api/v1/auth/me")

	assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/auth/me", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodGet, "/api/v1/auth/me", "10.0.0.1:1234", nil).Code)
}

func TestCerberusRateLimitMiddleware_ExemptRouteExemptForSession(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	exempt := []RouteKey{{Method: http.MethodGet, Path: "/api/v1/auth/me"}}
	pre := []gin.HandlerFunc{setAdminCredential(middleware.CredentialSession)}
	r := newRouteExemptRouter(cerb, pre, exempt, "/api/v1/auth/me")

	for i := 0; i < 3; i++ {
		assert.Equal(t, http.StatusOK, serve(r, http.MethodGet, "/api/v1/auth/me", "10.0.0.1:1234", nil).Code)
	}
}

func TestCerberusRateLimitMiddleware_NoExemptionsStillLimits(t *testing.T) {
	cerb := New(enabledLimitConfig(1, 86400, 1), nil)
	r := newRouteExemptRouter(cerb, nil, nil, "/api/v1/auth/login")

	assert.Equal(t, http.StatusOK, serve(r, http.MethodPost, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
	assert.Equal(t, http.StatusTooManyRequests, serve(r, http.MethodPost, "/api/v1/auth/login", "10.0.0.1:1234", nil).Code)
}
