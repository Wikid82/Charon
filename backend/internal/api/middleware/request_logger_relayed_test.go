package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// A request that arrived through a proxy with the relay marker is logged with relayed=true. A direct request has no
// such field.
func TestRequestLoggerMarksRelayedRequests(t *testing.T) {
	cases := []struct {
		name    string
		relayed bool
		want    bool
	}{
		{name: "relayed request", relayed: true, want: true},
		{name: "direct request", relayed: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buf := &bytes.Buffer{}
			logger.Init(true, buf)

			router := gin.New()
			router.Use(RequestID(), RelayedUnknownClient(), RequestLogger())
			router.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })

			req := httptest.NewRequest(http.MethodGet, "/ok", http.NoBody)
			req.RemoteAddr = "127.0.0.1:4321"
			if tc.relayed {
				req.Header.Set(selfhop.HeaderRelayed, "test-instance")
			}
			router.ServeHTTP(httptest.NewRecorder(), req)

			assert.Equal(t, tc.want, bytes.Contains(buf.Bytes(), []byte("relayed=true")), buf.String())
		})
	}
}
