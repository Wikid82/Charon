package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// relayedGuardRouter mounts the handler behind the relay marker middleware, as the API chain does, with an
// administrator caller.
func relayedGuardRouter(t *testing.T, method, path string, handler gin.HandlerFunc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RelayedUnknownClient(), func(c *gin.Context) {
		middleware.SetCaller(c, 1, string(models.RoleAdmin))
		c.Next()
	})
	r.Handle(method, path, handler)
	return r
}

// relayedGuardDo sends one request from the administrator address, with or without the relay marker.
func relayedGuardDo(r http.Handler, method, path, body string, relayed bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = aclGuardRemoteAddr + ":4242"
	if relayed {
		req.Header.Set(selfhop.HeaderRelayed, "test-instance")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// A relayed request is judged as the unknown client 0.0.0.0, so a management list that allows only the
// administrator's network would lock the caller out of the change. The direct request from that network is allowed.
func TestManagementAccessPut_RelayedCallerIsALockOut(t *testing.T) {
	whitelist := aclGuardRemoteAddr + "/32"
	db := aclGuardDB(t, &whitelist)
	require.NoError(t, db.Create(&models.Setting{Key: models.SecurityACLEnabledSettingKey, Value: "true", Category: "security", Type: "bool"}).Error)
	h := NewManagementAccessHandler(db, "", nil)
	r := relayedGuardRouter(t, http.MethodPut, "/security/management-access", h.Put)

	direct := relayedGuardDo(r, http.MethodPut, "/security/management-access", `{"list_uuids":["guard-list"]}`, false)
	require.Equal(t, http.StatusOK, direct.Code)

	relayed := relayedGuardDo(r, http.MethodPut, "/security/management-access", `{"list_uuids":["guard-list"]}`, true)
	require.Equal(t, http.StatusForbidden, relayed.Code)
	assert.Equal(t, codeManagementLockout, guardCode(t, relayed))
}

// callerAddressUnder reports the unknown client for a relayed request, whatever trust is proposed, because the
// relayed request has no verified client address to recompute.
func TestCallerAddressUnder_RelayedRequestIsUnknownClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RelayedUnknownClient())
	var got, gotAddr string
	r.GET("/", func(c *gin.Context) {
		got = callerAddressUnder(c, nil)
		gotAddr = callerAddress(c)
	})

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set(selfhop.HeaderRelayed, "test-instance")
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	r.ServeHTTP(httptest.NewRecorder(), req)

	assert.Equal(t, "0.0.0.0", got)
	assert.Equal(t, "0.0.0.0", gotAddr)
}
