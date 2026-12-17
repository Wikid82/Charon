package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security/selfhop"
)

// serveSecurityPostRelayed is serveSecurityPost behind the relay marker middleware, so the request is decided as an
// unknown client when it carries the marker.
func serveSecurityPostRelayed(path string, handler gin.HandlerFunc, remoteAddr, body string, relayed bool) *httptest.ResponseRecorder {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.POST(path, middleware.RelayedUnknownClient(), handler)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remoteAddr
	if relayed {
		req.Header.Set(selfhop.HeaderRelayed, "test-instance")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// A relayed loopback request is not local for Cerberus, so turning it off needs the break-glass code. The same
// loopback request without the marker is local and needs no code.
func TestSecurityHandler_Disable_RelayedLoopbackNeedsBreakGlass(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte(breakGlassCode), bcrypt.MinCost)
	require.NoError(t, err)

	cases := []struct {
		name    string
		relayed bool
		body    string
		status  int
		wantOff bool
	}{
		{name: "relayed without code is refused", relayed: true, body: `{}`, status: http.StatusUnauthorized},
		{name: "relayed with a wrong code is refused", relayed: true, body: `{"break_glass_token":"nope"}`, status: http.StatusUnauthorized},
		{name: "relayed with the code disables", relayed: true, body: `{"break_glass_token":"` + breakGlassCode + `"}`, status: http.StatusOK, wantOff: true},
		{name: "direct loopback without code disables", relayed: false, body: `{}`, status: http.StatusOK, wantOff: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTestDB(t)
			require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, Enabled: true, BreakGlassHash: string(hash)}).Error)
			h := NewSecurityHandler(config.SecurityConfig{}, db, nil)
			h.SetPasswordAttemptGuard(&fakePasswordGuard{allow: true})
			t.Cleanup(h.Close)

			w := serveSecurityPostRelayed("/security/disable", h.Disable, "127.0.0.1:5000", tc.body, tc.relayed)
			assert.Equal(t, tc.status, w.Code)

			var stored models.SecurityConfig
			require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&stored).Error)
			assert.Equal(t, !tc.wantOff, stored.Enabled)
		})
	}
}

// A relayed loopback request is judged as 0.0.0.0 on enable, so it is not on an admin allow-list that names the
// loopback address. The direct request from that address is on it and is allowed.
func TestSecurityHandler_Enable_RelayedLoopbackIsNotOnAdminAllowList(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, Enabled: false, AdminWhitelist: "127.0.0.1/32"}).Error)
	h := NewSecurityHandler(config.SecurityConfig{}, db, nil)
	t.Cleanup(h.Close)

	relayed := serveSecurityPostRelayed("/security/enable", h.Enable, "127.0.0.1:5000", `{}`, true)
	assert.Equal(t, http.StatusForbidden, relayed.Code)

	var stored models.SecurityConfig
	require.NoError(t, db.Where("name = ?", models.DefaultSecurityConfigName).First(&stored).Error)
	assert.False(t, stored.Enabled, "a refused enable leaves Cerberus off")

	direct := serveSecurityPostRelayed("/security/enable", h.Enable, "127.0.0.1:5000", `{}`, false)
	assert.Equal(t, http.StatusOK, direct.Code)
}
