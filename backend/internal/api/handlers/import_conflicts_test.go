package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/styxworks/charon/backend/internal/services"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
)

// failingListProxyHostSvc simulates a proxy host service whose List() fails.
type failingListProxyHostSvc struct{}

func (failingListProxyHostSvc) Create(*models.ProxyHost) error { return nil }
func (failingListProxyHostSvc) Update(*models.ProxyHost) error { return nil }
func (failingListProxyHostSvc) List() ([]models.ProxyHost, error) {
	return nil, errors.New("simulated list failure: secret detail")
}

// setupNoProxyHostTableDB returns a DB without the proxy_hosts table so that
// proxyHostSvc.List() fails.
func setupNoProxyHostTableDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "noph.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ImportSession{}))
	return db
}

func assertGenericListFailure(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "failed to check for existing hosts")
	assert.NotContains(t, w.Body.String(), "secret detail")
	assert.NotContains(t, w.Body.String(), "no such table")
}

func postImportJSON(r http.Handler, path string, payload any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDetectImportConflicts_Overlap(t *testing.T) {
	existing := []models.ProxyHost{{DomainNames: "a.example.com, B.Example.com", ForwardHost: "old"}}
	imported := []caddy.ParsedHost{
		{DomainNames: " b.example.COM ,c.example.com", ForwardHost: "new"},
		{DomainNames: "unrelated.example.com"},
	}

	conflicts, details := detectImportConflicts(existing, imported)

	assert.Equal(t, []string{" b.example.COM ,c.example.com"}, conflicts)
	require.Contains(t, details, " b.example.COM ,c.example.com")
	assert.Len(t, details, 1)
}

func TestDetectImportConflicts_NoConflicts(t *testing.T) {
	conflicts, details := detectImportConflicts(nil, []caddy.ParsedHost{{DomainNames: "x.example.com"}})
	assert.Empty(t, conflicts)
	assert.Empty(t, details)
}

func TestJSONImportHandler_Upload_OverlapReportedAsConflict(t *testing.T) {
	db := setupJSONTestDB(t)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "e1", DomainNames: "one.example.com, Two.Example.com", ForwardScheme: "http", ForwardHost: "old", ForwardPort: 80, Enabled: true,
	}).Error)

	router := gin.New()
	NewJSONImportHandler(db).RegisterRoutes(router.Group("/api/v1"))

	t.Run("charon format", func(t *testing.T) {
		content, _ := json.Marshal(CharonExport{Version: "1.0.0", ProxyHosts: []CharonProxyHost{
			{UUID: "n1", DomainNames: " two.example.com ,three.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
		}})
		w := postImportJSON(router, "/api/v1/import/json/upload", map[string]string{"content": string(content)})
		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotEmpty(t, resp["conflict_details"])
		assert.Contains(t, resp["preview"].(map[string]any)["conflicts"], " two.example.com ,three.example.com")
	})

	t.Run("npm format", func(t *testing.T) {
		content, _ := json.Marshal(NPMExport{ProxyHosts: []NPMProxyHost{
			{ID: 1, DomainNames: []string{"ONE.example.com", "other.example.com"}, ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
		}})
		w := postImportJSON(router, "/api/v1/import/json/upload", map[string]string{"content": string(content)})
		require.Equal(t, http.StatusOK, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotEmpty(t, resp["conflict_details"])
		assert.NotEmpty(t, resp["preview"].(map[string]any)["conflicts"])
	})
}

func TestNPMImportHandler_Upload_OverlapReportedAsConflict(t *testing.T) {
	db := setupNPMTestDB(t)
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: "e1", DomainNames: "one.example.com, Two.Example.com", ForwardScheme: "http", ForwardHost: "old", ForwardPort: 80, Enabled: true,
	}).Error)

	router := gin.New()
	NewNPMImportHandler(db).RegisterRoutes(router.Group("/api/v1"))

	content, _ := json.Marshal(NPMExport{ProxyHosts: []NPMProxyHost{
		{ID: 1, DomainNames: []string{"TWO.example.com", "extra.example.com"}, ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
	}})
	w := postImportJSON(router, "/api/v1/import/npm/upload", map[string]string{"content": string(content)})
	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp["conflict_details"])
	assert.NotEmpty(t, resp["preview"].(map[string]any)["conflicts"])
}

func TestJSONAndNPMImport_ListFailureFailsClosed(t *testing.T) {
	charonContent, _ := json.Marshal(CharonExport{Version: "1.0.0", ProxyHosts: []CharonProxyHost{
		{UUID: "n1", DomainNames: "a.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
	}})
	npmContent, _ := json.Marshal(NPMExport{ProxyHosts: []NPMProxyHost{
		{ID: 1, DomainNames: []string{"a.example.com"}, ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
	}})

	t.Run("json upload charon", func(t *testing.T) {
		router := gin.New()
		NewJSONImportHandler(setupNoProxyHostTableDB(t)).RegisterRoutes(router.Group("/api/v1"))
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/json/upload", map[string]string{"content": string(charonContent)}))
	})
	t.Run("json upload npm", func(t *testing.T) {
		router := gin.New()
		NewJSONImportHandler(setupNoProxyHostTableDB(t)).RegisterRoutes(router.Group("/api/v1"))
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/json/upload", map[string]string{"content": string(npmContent)}))
	})
	t.Run("npm upload", func(t *testing.T) {
		router := gin.New()
		NewNPMImportHandler(setupNoProxyHostTableDB(t)).RegisterRoutes(router.Group("/api/v1"))
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/npm/upload", map[string]string{"content": string(npmContent)}))
	})
	t.Run("json commit charon", func(t *testing.T) {
		db := setupNoProxyHostTableDB(t)
		h := NewJSONImportHandler(db)
		router := gin.New()
		h.RegisterRoutes(router.Group("/api/v1"))
		jsonSID := "sid-charon"
		var export CharonExport
		require.NoError(t, json.Unmarshal(charonContent, &export))
		jsonImportSessions.Put(jsonSID, jsonImportSession{SourceType: "charon", CharonExport: &export})
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/json/commit", map[string]any{"session_uuid": jsonSID, "resolutions": map[string]string{}}))
	})
	t.Run("json commit npm", func(t *testing.T) {
		db := setupNoProxyHostTableDB(t)
		h := NewJSONImportHandler(db)
		router := gin.New()
		h.RegisterRoutes(router.Group("/api/v1"))
		jsonSID := "sid-npm"
		var export NPMExport
		require.NoError(t, json.Unmarshal(npmContent, &export))
		jsonImportSessions.Put(jsonSID, jsonImportSession{SourceType: "npm", NPMExport: &export})
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/json/commit", map[string]any{"session_uuid": jsonSID, "resolutions": map[string]string{}}))
	})
	t.Run("npm commit", func(t *testing.T) {
		db := setupNoProxyHostTableDB(t)
		router := gin.New()
		NewNPMImportHandler(db).RegisterRoutes(router.Group("/api/v1"))
		var export NPMExport
		require.NoError(t, json.Unmarshal(npmContent, &export))
		npmImportSessions.Put("sid-npm-commit", export)
		assertGenericListFailure(t, postImportJSON(router, "/api/v1/import/npm/commit", map[string]any{"session_uuid": "sid-npm-commit", "resolutions": map[string]string{}}))
	})
}

func newCaddyfileImportHandlerWithFailingList(t *testing.T, mountPath string) (*ImportHandler, *MockImporterService) {
	t.Helper()
	db := setupNoProxyHostTableDB(t)
	mockSvc := new(MockImporterService)
	h := NewImportHandlerWithService(db, failingListProxyHostSvc{}, "caddy", t.TempDir(), mountPath, nil)
	h.importerservice = mockSvc
	return h, mockSvc
}

func importableResult() *caddy.ImportResult {
	return &caddy.ImportResult{Hosts: []caddy.ParsedHost{{DomainNames: "a.example.com", ForwardHost: "localhost", ForwardPort: 8080}}}
}

func adminRouter(register func(r *gin.Engine)) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		setAdminContext(c)
		c.Next()
	})
	register(r)
	return r
}

func TestImportHandler_ListFailureFailsClosed(t *testing.T) {
	t.Run("upload", func(t *testing.T) {
		h, mockSvc := newCaddyfileImportHandlerWithFailingList(t, "")
		mockSvc.On("NormalizeCaddyfile", mock.Anything).Return("a.example.com { reverse_proxy localhost:8080 }", nil)
		mockSvc.On("ImportFile", mock.Anything).Return(importableResult(), nil)
		r := adminRouter(func(r *gin.Engine) { r.POST("/upload", h.Upload) })
		assertGenericListFailure(t, postImportJSON(r, "/upload", map[string]string{"filename": "Caddyfile", "content": "x"}))
	})

	t.Run("upload multi", func(t *testing.T) {
		h, mockSvc := newCaddyfileImportHandlerWithFailingList(t, "")
		mockSvc.On("ImportFile", mock.Anything).Return(importableResult(), nil)
		r := adminRouter(func(r *gin.Engine) { r.POST("/upload-multi", h.UploadMulti) })
		w := postImportJSON(r, "/upload-multi", map[string]any{"files": []map[string]string{{"filename": "Caddyfile", "content": "a.example.com { reverse_proxy localhost:8080 }"}}})
		assertGenericListFailure(t, w)
	})

	t.Run("preview mount", func(t *testing.T) {
		mount := filepath.Join(t.TempDir(), "Caddyfile")
		require.NoError(t, os.WriteFile(mount, []byte("a.example.com { reverse_proxy localhost:8080 }"), 0o600))
		h, mockSvc := newCaddyfileImportHandlerWithFailingList(t, mount)
		mockSvc.On("ImportFile", mock.Anything).Return(importableResult(), nil)
		r := adminRouter(func(r *gin.Engine) { r.GET("/preview", h.GetPreview) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/preview", http.NoBody))
		assertGenericListFailure(t, w)
	})

	t.Run("commit", func(t *testing.T) {
		h, mockSvc := newCaddyfileImportHandlerWithFailingList(t, "")
		mockSvc.On("ImportFile", mock.Anything).Return(importableResult(), nil)
		uploads := filepath.Join(h.importDir, "uploads")
		require.NoError(t, os.MkdirAll(uploads, 0o750))
		sid := "list-fail-commit"
		require.NoError(t, os.WriteFile(filepath.Join(uploads, sid+".caddyfile"), []byte("a.example.com { reverse_proxy localhost:8080 }"), 0o600))
		seedUploadSession(t, h, sid, filepath.Join(uploads, sid+".caddyfile"))
		r := adminRouter(func(r *gin.Engine) { r.POST("/commit", h.Commit) })
		assertGenericListFailure(t, postImportJSON(r, "/commit", map[string]any{"session_uuid": sid, "resolutions": map[string]string{}}))
	})
}

// uploadThenOverwriteCommit uploads content, then commits resolving every
// imported domain with "overwrite", and returns the decoded commit response.
func uploadThenOverwriteCommit(t *testing.T, router http.Handler, uploadPath, commitPath, content, domain string) map[string]any {
	t.Helper()
	w := postImportJSON(router, uploadPath, map[string]string{"content": content})
	require.Equal(t, http.StatusOK, w.Code)
	var up map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &up))
	sid := up["session"].(map[string]any)["id"].(string)

	w = postImportJSON(router, commitPath, map[string]any{
		"session_uuid": sid,
		"resolutions":  map[string]string{domain: "overwrite"},
	})
	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func TestImportCommit_OverwriteMatchesOverlappingExistingHost(t *testing.T) {
	seed := func(t *testing.T, db *gorm.DB) models.ProxyHost {
		t.Helper()
		host := models.ProxyHost{UUID: "existing-uuid", DomainNames: "keep.example.com, Target.Example.com", ForwardScheme: "http", ForwardHost: "old", ForwardPort: 80, Enabled: true}
		require.NoError(t, db.Create(&host).Error)
		return host
	}
	assertOverwritten := func(t *testing.T, db *gorm.DB, original models.ProxyHost, resp map[string]any) {
		t.Helper()
		assert.Equal(t, float64(1), resp["updated"])
		assert.Equal(t, float64(0), resp["created"])
		var hosts []models.ProxyHost
		require.NoError(t, db.Find(&hosts).Error)
		require.Len(t, hosts, 1)
		assert.Equal(t, original.ID, hosts[0].ID)
		assert.Equal(t, "new", hosts[0].ForwardHost)
	}

	npmContent, _ := json.Marshal(NPMExport{ProxyHosts: []NPMProxyHost{
		{ID: 1, DomainNames: []string{"target.example.com"}, ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
	}})
	charonContent, _ := json.Marshal(CharonExport{Version: "1.0.0", ProxyHosts: []CharonProxyHost{
		{UUID: "n1", DomainNames: "target.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080, Enabled: boolPtr(true)},
	}})

	t.Run("npm handler", func(t *testing.T) {
		db := setupNPMTestDB(t)
		orig := seed(t, db)
		router := gin.New()
		NewNPMImportHandler(db).RegisterRoutes(router.Group("/api/v1"))
		resp := uploadThenOverwriteCommit(t, router, "/api/v1/import/npm/upload", "/api/v1/import/npm/commit", string(npmContent), "target.example.com")
		assertOverwritten(t, db, orig, resp)
	})
	t.Run("json handler npm format", func(t *testing.T) {
		db := setupJSONTestDB(t)
		orig := seed(t, db)
		router := gin.New()
		NewJSONImportHandler(db).RegisterRoutes(router.Group("/api/v1"))
		resp := uploadThenOverwriteCommit(t, router, "/api/v1/import/json/upload", "/api/v1/import/json/commit", string(npmContent), "target.example.com")
		assertOverwritten(t, db, orig, resp)
	})
	t.Run("json handler charon format", func(t *testing.T) {
		db := setupJSONTestDB(t)
		orig := seed(t, db)
		router := gin.New()
		NewJSONImportHandler(db).RegisterRoutes(router.Group("/api/v1"))
		resp := uploadThenOverwriteCommit(t, router, "/api/v1/import/json/upload", "/api/v1/import/json/commit", string(charonContent), "target.example.com")
		assertOverwritten(t, db, orig, resp)
	})
}

func (f failingListProxyHostSvc) CreateImported(_ *services.ImportNameBudget, host *models.ProxyHost, _ ...string) error {
	return f.Create(host)
}

func (f failingListProxyHostSvc) OverwriteImported(_ *services.ImportNameBudget, id uint, upd services.ImportedHostUpdate) error {
	return f.Update(overwriteHostOf(id, upd))
}

func TestDetectImportConflicts_PromptNotImportedSwitchesOffOnlyAUngatedHost(t *testing.T) {
	existing := []models.ProxyHost{
		{ID: 1, DomainNames: "ungated.example.com", Enabled: true},
		{ID: 2, DomainNames: "gated.example.com", Enabled: true, BasicAuthEnabled: true},
	}
	ungated := caddy.ParsedHost{DomainNames: "ungated.example.com", PromptNotImported: true}
	gated := caddy.ParsedHost{DomainNames: "gated.example.com", PromptNotImported: true}

	_, details := detectImportConflicts(existing, []caddy.ParsedHost{ungated, gated})

	assert.Equal(t, []string{services.ImportChangeHostSwitchedOff}, details["ungated.example.com"]["protection_changes"])
	assert.Equal(t, []string{}, details["gated.example.com"]["protection_changes"], "a host that keeps its prompt stays on")
}
