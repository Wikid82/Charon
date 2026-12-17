package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// attachCredentialCaller makes every request in the router an admin caller that authenticated with credential.
func attachCredentialCaller(r *gin.Engine, credential middleware.CredentialKind) {
	r.Use(func(c *gin.Context) {
		middleware.SetCaller(c, 1, string(models.RoleAdmin))
		middleware.SetCallerCredential(c, credential)
		c.Next()
	})
}

// sendJSON sends a JSON body to the router and returns the recorder.
func sendJSON(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// setupKeyProxyHostRouter returns a router whose caller authenticated with credential, plus the database.
func setupKeyProxyHostRouter(t *testing.T, credential middleware.CredentialKind) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.SecurityHeaderProfile{},
		&models.Notification{}, &models.NotificationProvider{}, &models.Setting{}, &models.AccessList{}))

	h := NewProxyHostHandler(db, nil, services.NewNotificationService(db, nil), nil)
	r := gin.New()
	attachCredentialCaller(r, credential)
	h.RegisterRoutes(r.Group("/api/v1"))
	return r, db
}

// seedGuardedHost stores a host that already carries raw configuration and an access list.
func seedGuardedHost(t *testing.T, db *gorm.DB) models.ProxyHost {
	t.Helper()
	accessList := uint(7)
	require.NoError(t, db.Create(&models.AccessList{ID: accessList, UUID: uuid.NewString(), Name: "guarded-acl", Type: "whitelist", Enabled: true}).Error)
	host := models.ProxyHost{
		UUID: uuid.NewString(), Name: "guarded", DomainNames: "guarded.test.com",
		ForwardScheme: "http", ForwardHost: "localhost", ForwardPort: 8080, Enabled: true,
		AdvancedConfig: `{"handle":[]}`, AccessListID: &accessList,
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

func TestProxyHostKeyCaller_CreateWithRawConfigIsRefused(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", map[string]any{
		"name": "raw", "domain_names": "raw.test.com", "forward_scheme": "http",
		"forward_host": "localhost", "forward_port": 8080, "advanced_config": `{"handle":[]}`,
	})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "session_required")

	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestProxyHostKeyCaller_CreateWithoutRawConfigIsAllowed(t *testing.T) {
	r, _ := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)

	w := sendJSON(t, r, http.MethodPost, "/api/v1/proxy-hosts", map[string]any{
		"name": "plain", "domain_names": "plain.test.com", "forward_scheme": "http",
		"forward_host": "localhost", "forward_port": 8080,
	})
	assert.Equal(t, http.StatusCreated, w.Code, w.Body.String())
}

func TestProxyHostKeyCaller_UpdateChangingRawConfigIsRefused(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
	host := seedGuardedHost(t, db)
	path := "/api/v1/proxy-hosts/" + host.UUID

	changed := sendJSON(t, r, http.MethodPut, path, map[string]any{"advanced_config": `{"handle":[{"x":1}]}`})
	assert.Equal(t, http.StatusForbidden, changed.Code, changed.Body.String())

	cleared := sendJSON(t, r, http.MethodPut, path, map[string]any{"advanced_config": ""})
	assert.Equal(t, http.StatusForbidden, cleared.Code, cleared.Body.String())

	var stored models.ProxyHost
	require.NoError(t, db.First(&stored, host.ID).Error)
	assert.Equal(t, `{"handle":[]}`, stored.AdvancedConfig)
}

func TestProxyHostKeyCaller_UpdateChangingAccessListIsRefused(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
	host := seedGuardedHost(t, db)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{"access_list_id": nil})
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	var stored models.ProxyHost
	require.NoError(t, db.First(&stored, host.ID).Error)
	require.NotNil(t, stored.AccessListID)
	assert.Equal(t, uint(7), *stored.AccessListID)
}

func TestProxyHostKeyCaller_UpdateOtherFieldsKeepsRawConfigAndIsAllowed(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialAPIKey)
	host := seedGuardedHost(t, db)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{
		"name": "renamed", "advanced_config": `{"handle":[]}`, "access_list_id": 7,
	})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestProxyHostSessionCaller_UpdateRawConfigIsAllowed(t *testing.T) {
	r, db := setupKeyProxyHostRouter(t, middleware.CredentialSession)
	host := seedGuardedHost(t, db)

	w := sendJSON(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, map[string]any{"advanced_config": ""})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// setupKeyAccessListRouter returns a router whose caller authenticated with credential, and a database holding one
// list that protects Charon's own interface and one that does not.
func setupKeyAccessListRouter(t *testing.T, credential middleware.CredentialKind) (r *gin.Engine, db *gorm.DB, managed, plain models.AccessList) {
	t.Helper()
	db = testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.AccessList{}, &models.ProxyHost{}))

	managed = models.AccessList{UUID: uuid.NewString(), Name: "management", Type: "whitelist", IPRules: "[]"}
	plain = models.AccessList{UUID: uuid.NewString(), Name: "plain", Type: "whitelist", IPRules: "[]"}
	require.NoError(t, db.Create(&managed).Error)
	require.NoError(t, db.Create(&plain).Error)
	setting := models.Setting{Key: security.ManagementListsSettingKey, Value: `["` + managed.UUID + `"]`}
	require.NoError(t, db.Create(&setting).Error)

	r = gin.New()
	attachCredentialCaller(r, credential)
	h := NewAccessListHandler(db)
	r.PUT("/access-lists/:id", h.Update)
	r.DELETE("/access-lists/:id", h.Delete)
	return r, db, managed, plain
}

func TestAccessListKeyCaller_ManagementListCannotBeUpdatedOrDeleted(t *testing.T) {
	r, db, managed, _ := setupKeyAccessListRouter(t, middleware.CredentialAPIKey)
	path := "/access-lists/" + managed.UUID

	put := sendJSON(t, r, http.MethodPut, path, map[string]any{"name": "renamed", "type": "whitelist", "ip_rules": "[]"})
	assert.Equal(t, http.StatusForbidden, put.Code, put.Body.String())
	assert.Contains(t, put.Body.String(), "session_required")

	del := sendJSON(t, r, http.MethodDelete, path, nil)
	assert.Equal(t, http.StatusForbidden, del.Code, del.Body.String())

	var stored models.AccessList
	require.NoError(t, db.Where("uuid = ?", managed.UUID).First(&stored).Error)
	assert.Equal(t, "management", stored.Name)
}

func TestAccessListKeyCaller_OtherListsCanBeUpdated(t *testing.T) {
	r, _, _, plain := setupKeyAccessListRouter(t, middleware.CredentialAPIKey)

	w := sendJSON(t, r, http.MethodPut, "/access-lists/"+plain.UUID, map[string]any{"name": "renamed", "type": "whitelist", "ip_rules": "[]"})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestAccessListSessionCaller_ManagementListCanBeUpdated(t *testing.T) {
	r, _, managed, _ := setupKeyAccessListRouter(t, middleware.CredentialSession)

	w := sendJSON(t, r, http.MethodPut, "/access-lists/"+managed.UUID, map[string]any{"name": "renamed", "type": "whitelist", "ip_rules": "[]"})
	assert.NotEqual(t, http.StatusForbidden, w.Code, w.Body.String())
}
