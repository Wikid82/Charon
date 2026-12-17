package cerberus_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// relayedLoopbackStatus sends one GET through the relay marker middleware and the Cerberus middleware.
// The request comes from the loopback address, as a same-machine proxy does. When relayed is true it
// carries the relay marker, so the request is judged as an unknown client.
func relayedLoopbackStatus(t *testing.T, c *cerberus.Cerberus, relayed bool) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RelayedUnknownClient(), c.Middleware())
	r.GET("/", func(ctx *gin.Context) { ctx.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = "127.0.0.1:4321"
	if relayed {
		req.Header.Set(selfhop.HeaderRelayed, "test-instance")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

// A relayed loopback request is judged as an unknown client, not as 127.0.0.1, so a list that allows only
// loopback refuses it while the direct loopback request is allowed.
func TestCerberus_RelayedLoopbackIsJudgedAsUnknownClient(t *testing.T) {
	db := setupDB(t)
	acl := &models.AccessList{UUID: "loopback-only", Name: "Loopback", Type: "whitelist", IPRules: `[{"cidr":"127.0.0.0/8"}]`, Enabled: true}
	require.NoError(t, db.Create(acl).Error)
	managementSetting(t, db, acl.UUID)

	c := cerberus.New(config.SecurityConfig{ACLMode: "enabled"}, db)
	assert.Equal(t, http.StatusOK, relayedLoopbackStatus(t, c, false), "a direct loopback request is allowed")
	assert.Equal(t, http.StatusForbidden, relayedLoopbackStatus(t, c, true), "a relayed loopback request is refused")
}

// With no management list chosen, a relayed loopback request passes, as the interface is not restricted.
func TestCerberus_RelayedLoopbackPassesWithoutManagementList(t *testing.T) {
	db := setupDB(t)
	c := cerberus.New(config.SecurityConfig{ACLMode: "enabled"}, db)
	assert.Equal(t, http.StatusOK, relayedLoopbackStatus(t, c, true))
}
