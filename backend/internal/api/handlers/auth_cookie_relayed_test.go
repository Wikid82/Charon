package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// A sign-in cookie set for a relayed loopback request over plain HTTP is marked Secure, so the browser drops it. The
// delivering proxy is not a verified client, so the request is not treated as local. The direct loopback request over
// plain HTTP keeps the cookie usable over HTTP.
func TestSetSecureCookie_RelayedLoopbackOverHTTPIsSecure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name       string
		relayed    bool
		wantSecure bool
	}{
		{name: "direct loopback over HTTP is not Secure", relayed: false, wantSecure: false},
		{name: "relayed loopback over HTTP is Secure", relayed: true, wantSecure: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			_ = r.SetTrustedProxies(nil)
			r.GET("/", middleware.RelayedUnknownClient(), func(c *gin.Context) {
				setSecureCookie(c, "auth_token", "abc", 60, security.TrustedProxyMatcher{})
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = "127.0.0.1:5000"
			if tc.relayed {
				req.Header.Set(selfhop.HeaderRelayed, "test-instance")
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			cookie := w.Header().Get("Set-Cookie")
			assert.NotEmpty(t, cookie)
			assert.Equal(t, tc.wantSecure, strings.Contains(cookie, "; Secure"), "Set-Cookie: %s", cookie)
		})
	}
}
