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

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// standardUserPathRouter serves the proxy host routes to a standard (non-admin) user.
func standardUserPathRouter(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	ns := services.NewNotificationService(db, nil)
	h := NewProxyHostHandler(db, nil, ns, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.RoleKey, string(models.RoleUser))
		c.Next()
	})
	h.RegisterRoutes(r.Group("/api/v1"))
	return r
}

func pathPrefixRequest(t *testing.T, r *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func responsePathPrefix(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	value, ok := body["path_prefix"].(string)
	require.True(t, ok, "path_prefix must always be present as a string")
	return value
}

func TestProxyHostCreate_AcceptsPathPrefixAndReturnsIt(t *testing.T) {
	r, db := setupUpdateTestRouter(t)

	rec := pathPrefixRequest(t, r, http.MethodPost, "/api/v1/proxy-hosts",
		`{"name":"deploy","domain_names":"app.example.com","forward_scheme":"http","forward_host":"10.0.0.1","forward_port":8080,"path_prefix":"/deploy/"}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "/deploy", responsePathPrefix(t, rec))

	var stored models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "app.example.com").First(&stored).Error)
	assert.Equal(t, "/deploy", stored.PathPrefix)
}

func TestProxyHostCreate_OmittedPathPrefixIsEmptyInResponse(t *testing.T) {
	r, _ := setupUpdateTestRouter(t)

	rec := pathPrefixRequest(t, r, http.MethodPost, "/api/v1/proxy-hosts",
		`{"name":"plain","domain_names":"plain.example.com","forward_scheme":"http","forward_host":"10.0.0.1","forward_port":8080}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Empty(t, responsePathPrefix(t, rec))
}

func TestProxyHostCreate_RefusesInvalidPathPrefixWithFixedMessage(t *testing.T) {
	r, db := setupUpdateTestRouter(t)

	rec := pathPrefixRequest(t, r, http.MethodPost, "/api/v1/proxy-hosts",
		`{"name":"bad","domain_names":"bad.example.com","forward_scheme":"http","forward_host":"10.0.0.1","forward_port":8080,"path_prefix":"/a%20b"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	var body map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, services.ErrPathPrefixForm.Error(), body["error"])
	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestProxyHostCreate_StandardUserCanSetPathPrefix(t *testing.T) {
	_, db := setupUpdateTestRouter(t)
	r := standardUserPathRouter(t, db)

	rec := pathPrefixRequest(t, r, http.MethodPost, "/api/v1/proxy-hosts",
		`{"name":"user","domain_names":"user.example.com","forward_scheme":"http","forward_host":"10.0.0.1","forward_port":8080,"path_prefix":"/deploy"}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "/deploy", responsePathPrefix(t, rec))
}

func TestProxyHostUpdate_ChangesPathPrefixAndPersists(t *testing.T) {
	r, db := setupUpdateTestRouter(t)
	host := createTestProxyHost(t, db, "upd-prefix")

	rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, `{"path_prefix":"/deploy"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "/deploy", responsePathPrefix(t, rec))
	var stored models.ProxyHost
	require.NoError(t, db.First(&stored, host.ID).Error)
	assert.Equal(t, "/deploy", stored.PathPrefix)
}

func TestProxyHostUpdate_AbsentPathPrefixKeepsValue(t *testing.T) {
	r, db := setupUpdateTestRouter(t)
	host := createTestProxyHost(t, db, "keep-prefix")
	require.NoError(t, db.Model(&host).Update("path_prefix", "/keep").Error)

	rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, `{"name":"renamed"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "/keep", responsePathPrefix(t, rec))
}

func TestProxyHostUpdate_EmptyPathPrefixClears(t *testing.T) {
	r, db := setupUpdateTestRouter(t)
	host := createTestProxyHost(t, db, "clear-prefix")
	require.NoError(t, db.Model(&host).Update("path_prefix", "/deploy").Error)

	rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, `{"path_prefix":""}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Empty(t, responsePathPrefix(t, rec))
}

func TestProxyHostUpdate_NonStringPathPrefixIsRefused(t *testing.T) {
	r, db := setupUpdateTestRouter(t)
	host := createTestProxyHost(t, db, "nonstring-prefix")

	for _, body := range []string{`{"path_prefix":5}`, `{"path_prefix":null}`, `{"path_prefix":["/deploy"]}`} {
		rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
		assert.Contains(t, rec.Body.String(), "path_prefix must be a string", body)
	}
}

func TestProxyHostUpdate_InvalidPathPrefixIsRefused(t *testing.T) {
	r, db := setupUpdateTestRouter(t)
	host := createTestProxyHost(t, db, "invalid-update-prefix")

	rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, `{"path_prefix":"/emergency/security-reset"}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), services.ErrPathPrefixRecovery.Error())
}

func TestProxyHostUpdate_StandardUserCanChangePathPrefix(t *testing.T) {
	_, db := setupUpdateTestRouter(t)
	r := standardUserPathRouter(t, db)
	host := createTestProxyHost(t, db, "user-update-prefix")

	rec := pathPrefixRequest(t, r, http.MethodPut, "/api/v1/proxy-hosts/"+host.UUID, `{"path_prefix":"/deploy"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "/deploy", responsePathPrefix(t, rec))
}

func TestProxyHostCreatedEventData_AlwaysCarriesPath(t *testing.T) {
	withPrefix := &models.ProxyHost{Name: "web", DomainNames: "app.example.com", PathPrefix: "/deploy"}
	data := proxyHostCreatedEventData(withPrefix)
	assert.Equal(t, "/deploy", data["Path"])
	assert.Equal(t, "app.example.com", data["Domains"], "the existing Domains key is unchanged")
	assert.Equal(t, "created", data["Action"])

	hostOnly := &models.ProxyHost{Name: "web", DomainNames: "app.example.com"}
	data = proxyHostCreatedEventData(hostOnly)
	value, present := data["Path"]
	assert.True(t, present, "the Path key is always included, even when empty")
	assert.Empty(t, value)
}
