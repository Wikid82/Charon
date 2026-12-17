package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// TestEmergencyAccess_RelayedLoopbackIsNotGranted: a request from loopback with the correct token is granted the
// emergency access flag only when it is a direct request. A relayed request is an unknown client, so it is not in the
// management networks and the flag is not set, even when the proxy that delivered it runs on the same machine.
func TestEmergencyAccess_RelayedLoopbackIsNotGranted(t *testing.T) {
	const token = "test-token-that-meets-minimum-length-requirement-32-chars"
	gin.SetMode(gin.TestMode)
	t.Setenv(EmergencyTokenEnvVar, token)

	cases := []struct {
		name    string
		relayed bool
		want    bool
	}{
		{name: "direct loopback request is granted", relayed: false, want: true},
		{name: "relayed loopback request is not granted", relayed: true, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.Use(RelayedUnknownClient(), EmergencyBypass([]string{"127.0.0.0/8"}, nil))
			var granted bool
			router.GET("/test", func(c *gin.Context) {
				granted = IsEmergencyBypass(c)
				c.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/test", http.NoBody)
			req.RemoteAddr = "127.0.0.1:12345"
			req.Header.Set(EmergencyTokenHeader, token)
			if tc.relayed {
				req.Header.Set(selfhop.HeaderRelayed, "test-instance")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, tc.want, granted)
		})
	}
}
