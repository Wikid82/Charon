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
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
)

// setupForwardAuthProxyHostTest returns a proxy host router whose gateway is configured as a single-container
// deployment (self upstream port 8080). ready controls whether the public URL and cookie domain are set.
func setupForwardAuthProxyHostTest(t *testing.T, ready bool) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db := OpenTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&models.ProxyHost{},
		&models.Location{},
		&models.Notification{},
		&models.NotificationProvider{},
		&models.Setting{},
		&models.SecurityAudit{},
	))
	if ready {
		setHandlerTestSetting(t, db, utils.PublicURLSettingKey, "https://portal.example.com")
		setHandlerTestSetting(t, db, services.ForwardAuthCookieDomainKey, "example.com")
	}

	fa := services.NewForwardAuthService(db)
	fa.SetDeployment(true, "8080")
	h := NewProxyHostHandler(db, nil, services.NewNotificationService(db, nil), nil)
	h.SetForwardAuth(fa)

	r := gin.New()
	attachTestAdminRole(r)
	api := r.Group("/api/v1")
	h.RegisterRoutes(api)
	return r, db
}

func postProxyHost(t *testing.T, r *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/proxy-hosts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestProxyHostCreate_ForwardAuthEligibility(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		ready    bool
		body     string
		status   int
		code     string
		noSaved  bool
		expectFA bool
	}{
		{
			name:   "enabling without a configured gateway is refused",
			ready:  false,
			body:   `{"domain_names":"app.example.com","forward_host":"up","forward_port":80,"forward_auth_enabled":true}`,
			status: http.StatusBadRequest, code: "forward_auth_not_ready", noSaved: true,
		},
		{
			name:   "IP-literal domain is refused",
			ready:  true,
			body:   `{"domain_names":"10.0.0.5","forward_host":"up","forward_port":80,"forward_auth_enabled":true}`,
			status: http.StatusBadRequest, code: "forward_auth_ip_domain", noSaved: true,
		},
		{
			name:   "domain outside the cookie domain is refused",
			ready:  true,
			body:   `{"domain_names":"app.elsewhere.net","forward_host":"up","forward_port":80,"forward_auth_enabled":true}`,
			status: http.StatusBadRequest, code: "forward_auth_domain_outside_cookie_domain", noSaved: true,
		},
		{
			name:   "upstream that is Charon itself is refused",
			ready:  true,
			body:   `{"domain_names":"app.example.com","forward_host":"localhost","forward_port":8080,"forward_auth_enabled":true}`,
			status: http.StatusBadRequest, code: "forward_auth_self_upstream", noSaved: true,
		},
		{
			name:     "eligible host is created with the gateway on",
			ready:    true,
			body:     `{"domain_names":"app.example.com","forward_host":"up","forward_port":80,"forward_auth_enabled":true}`,
			status:   http.StatusCreated,
			expectFA: true,
		},
		{
			name:     "host with the gateway off is created without checks",
			ready:    false,
			body:     `{"domain_names":"app.example.com","forward_host":"up","forward_port":80}`,
			status:   http.StatusCreated,
			expectFA: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, db := setupForwardAuthProxyHostTest(t, tt.ready)
			w := postProxyHost(t, r, tt.body)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.code != "" {
				var body map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
				assert.Equal(t, tt.code, body["error_code"])
				assert.NotEmpty(t, body["error"])
			}
			var count int64
			require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
			if tt.noSaved {
				assert.Equal(t, int64(0), count, "a refused host must not be stored")
			} else {
				assert.Equal(t, int64(1), count)
				var stored models.ProxyHost
				require.NoError(t, db.First(&stored).Error)
				assert.Equal(t, tt.expectFA, stored.ForwardAuthEnabled)
			}
		})
	}
}

func TestProxyHostCreate_LocationUpstreamThatIsCharonIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)
	body := `{"domain_names":"app.example.com","forward_host":"up","forward_port":80,"forward_auth_enabled":true,
		"locations":[{"path":"/api","forward_scheme":"http","forward_host":"127.0.0.1","forward_port":8080}]}`
	w := postProxyHost(t, r, body)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "forward_auth_self_upstream")

	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

func TestProxyHostUpdate_TurningGatewayOnRequiresReadiness(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, false)
	host := models.ProxyHost{
		UUID: "gateway-host", Name: "gateway", DomainNames: "app.example.com", ForwardScheme: "http",
		ForwardHost: "up", ForwardPort: 80, Enabled: true,
	}
	require.NoError(t, db.Create(&host).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/gateway-host", strings.NewReader(`{"forward_auth_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "forward_auth_not_ready")

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", "gateway-host").First(&stored).Error)
	assert.False(t, stored.ForwardAuthEnabled)
}

func TestProxyHostUpdate_TurningGatewayOnWhenReady(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)
	host := models.ProxyHost{
		UUID: "gateway-ok", Name: "gateway", DomainNames: "app.example.com", ForwardScheme: "http",
		ForwardHost: "up", ForwardPort: 80, Enabled: true,
	}
	require.NoError(t, db.Create(&host).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/gateway-ok", strings.NewReader(`{"forward_auth_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var stored models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", "gateway-ok").First(&stored).Error)
	assert.True(t, stored.ForwardAuthEnabled)
}

func TestProxyHostUpdate_EnabledHostMovedOutsideCookieDomainIsRefused(t *testing.T) {
	t.Parallel()
	r, db := setupForwardAuthProxyHostTest(t, true)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "moving", Name: "moving", DomainNames: "app.example.com", ForwardScheme: "http",
		ForwardHost: "up", ForwardPort: 80, Enabled: true, ForwardAuthEnabled: true,
	}).Error)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/proxy-hosts/moving", strings.NewReader(`{"domain_names":"app.elsewhere.net"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "forward_auth_domain_outside_cookie_domain")
}

func TestRespondForwardAuthRefused_IgnoresOtherErrors(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	assert.False(t, respondForwardAuthRefused(c, assert.AnError))
	assert.Equal(t, http.StatusOK, w.Code)
}
