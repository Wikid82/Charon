package routes_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/routes"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// createIconTestHost stores an enabled proxy host with a fresh UUID and returns it.
func createIconTestHost(t *testing.T, db *gorm.DB) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID:          uuid.NewString(),
		Name:          "Icon route host",
		DomainNames:   "icon-route.example.com",
		ForwardScheme: "http",
		ForwardHost:   "10.0.0.7",
		ForwardPort:   8080,
		Enabled:       true,
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

// passthroughToken creates a passthrough account with nothing granted and returns a bearer token for it.
func passthroughToken(t *testing.T, db *gorm.DB) string {
	t.Helper()
	return bearerTokenFor(t, db, &models.User{UUID: uuid.NewString(), Email: "guest-icons@example.com", Role: models.RolePassthrough, Enabled: true, PermissionMode: models.PermissionModeDenyAll})
}

// bearerTokenFor stores user and returns a bearer token that authenticates as it.
func bearerTokenFor(t *testing.T, db *gorm.DB, user *models.User) string {
	t.Helper()
	require.NoError(t, db.Create(user).Error)
	token, err := services.NewAuthService(db, routes.ExportedTestConfig(t, config.Config{JWTSecret: "test-secret"})).GenerateToken(user)
	require.NoError(t, err)
	return token
}

// doIconRequest sends a request with a bearer token and an optional body.
func doIconRequest(router http.Handler, method, path, token string, body []byte, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// TestHostIconRoutes_ResolveToTheIconHandlers proves each icon route is registered with the right method and reaches
// its own handler on the production router. Each answer is specific to its handler, not a generic 404 or 405.
func TestHostIconRoutes_ResolveToTheIconHandlers(t *testing.T) {
	router, db, adminToken := setupBackupRoutingTestRouter(t)
	host := createIconTestHost(t, db)
	iconPath := "/api/v1/proxy-hosts/" + host.UUID + "/icon"

	tests := []struct {
		name        string
		method      string
		path        string
		body        string
		contentType string
		status      int
		errorCode   string
	}{
		{"library search", http.MethodGet, "/api/v1/host-icons/library", "", "", http.StatusBadRequest, "icon_query_invalid"},
		{"icon read", http.MethodGet, iconPath, "", "", http.StatusNotFound, "icon_not_found"},
		{"icon delete", http.MethodDelete, iconPath, "", "", http.StatusOK, ""},
		{"icon put refuses upload source", http.MethodPut, iconPath, `{"source":"upload"}`, "application/json", http.StatusBadRequest, "icon_source_invalid"},
		{"icon post needs multipart", http.MethodPost, iconPath, "not multipart", "text/plain", http.StatusBadRequest, "icon_image_invalid"},
		{"served icon", http.MethodGet, "/api/v1/auth/host-icons/" + host.UUID, "", "", http.StatusNotFound, "icon_not_found"},
		{"link preview", http.MethodPost, "/api/v1/host-icons/link-preview", `{"url":"http://example.com/i.png"}`, "application/json", http.StatusBadRequest, "icon_link_invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := doIconRequest(router, tt.method, tt.path, adminToken, []byte(tt.body), tt.contentType)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.errorCode != "" {
				assert.Contains(t, w.Body.String(), `"error_code":"`+tt.errorCode+`"`)
			}
		})
	}
}

// TestHostIconRoutes_PassthroughIsRefusedOnManagementRoutes proves a passthrough account cannot read, change or
// delete icons, while the served image route is still reachable to answer a host it may not open with 404.
func TestHostIconRoutes_PassthroughIsRefusedOnManagementRoutes(t *testing.T) {
	router, db, _ := setupBackupRoutingTestRouter(t)
	host := createIconTestHost(t, db)
	guest := passthroughToken(t, db)
	iconPath := "/api/v1/proxy-hosts/" + host.UUID + "/icon"

	refused := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/host-icons/library?q=jelly"},
		{http.MethodGet, iconPath},
		{http.MethodPut, iconPath},
		{http.MethodPost, iconPath},
		{http.MethodDelete, iconPath},
		{http.MethodPost, "/api/v1/host-icons/link-preview"},
	}
	for _, r := range refused {
		w := doIconRequest(router, r.method, r.path, guest, []byte(`{"source":"selfhst","reference":"x"}`), "application/json")
		assert.Equal(t, http.StatusForbidden, w.Code, "%s %s", r.method, r.path)
	}

	w := doIconRequest(router, http.MethodGet, "/api/v1/auth/host-icons/"+host.UUID, guest, nil, "")
	assert.Equal(t, http.StatusNotFound, w.Code, "ungranted host image is hidden")
	assert.Contains(t, w.Body.String(), `"error_code":"icon_not_found"`)
}

// TestHostIconRoutes_UserRoleReachesLinkPreview proves a role=user caller is allowed through to the link preview: the
// answer is the handler's own validation refusal, not the 403 the passthrough role gets.
func TestHostIconRoutes_UserRoleReachesLinkPreview(t *testing.T) {
	router, db, _ := setupBackupRoutingTestRouter(t)
	editor := &models.User{UUID: uuid.NewString(), Email: "editor-icons@example.com", Role: models.RoleUser, Enabled: true}
	token := bearerTokenFor(t, db, editor)

	w := doIconRequest(router, http.MethodPost, "/api/v1/host-icons/link-preview", token, []byte(`{"url":"http://example.com/i.png"}`), "application/json")
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"error_code":"icon_link_invalid"`)
}
