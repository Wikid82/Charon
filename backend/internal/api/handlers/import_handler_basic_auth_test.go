package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// recordingProxyHostService keeps the hosts that the import commit creates.
type recordingProxyHostService struct {
	*mockProxyHostService
	created []models.ProxyHost
}

func (r *recordingProxyHostService) CreateImported(_ *services.ImportNameBudget, host *models.ProxyHost, _ ...string) error {
	r.created = append(r.created, *host)
	return nil
}

// gatedImportResult returns an import result with one password-protected host and the bcrypt hash it carries.
func gatedImportResult(t *testing.T) (result *caddy.ImportResult, hash string) {
	t.Helper()
	var err error
	hash, err = models.HashPassword("correct-horse-battery")
	require.NoError(t, err)
	return &caddy.ImportResult{Hosts: []caddy.ParsedHost{{
		DomainNames:           "ba.example.com",
		ForwardScheme:         "http",
		ForwardHost:           "upstream",
		ForwardPort:           8080,
		BasicAuthEnabled:      true,
		BasicAuthUsername:     "alice",
		BasicAuthPasswordHash: hash,
	}}}, hash
}

// assertPreviewHidesHash pins the preview contract: the gate flag is visible, the stored hash is not.
func assertPreviewHidesHash(t *testing.T, body, hash string) {
	t.Helper()
	assert.Contains(t, body, `"basic_auth_enabled":true`)
	assert.NotContains(t, body, hash)
	assert.NotContains(t, body, "basic_auth_password_hash")
}

// gatePost sends a JSON request through the import routes as an administrator.
func gatePost(t *testing.T, h *ImportHandler, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBuffer(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router := gin.New()
	addAdminMiddleware(router)
	h.RegisterRoutes(router.Group("/api/v1"))
	router.ServeHTTP(w, req)
	return w
}

func TestPreviewJSON_NilIsSafe(t *testing.T) {
	raw, err := json.Marshal(previewJSON(nil))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "basic_auth_password_hash")
}

func TestPreviewJSON_StripsStoredHashAndKeepsFlags(t *testing.T) {
	result, hash := gatedImportResult(t)
	raw, err := json.Marshal(previewJSON(result))
	require.NoError(t, err)
	assertPreviewHidesHash(t, string(raw), hash)
	// The original result still carries the hash, because Commit reads it from the stored session.
	assert.Equal(t, hash, result.Hosts[0].BasicAuthPasswordHash)
}

func TestUpload_PreviewOmitsBasicAuthHashButSessionKeepsIt(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedImportResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}

		w := gatePost(t, handler, "/api/v1/import/upload", map[string]string{
			"content":  "ba.example.com { basic_auth { alice " + hash + " } }",
			"filename": "test.caddyfile",
		})
		require.Equal(t, http.StatusOK, w.Code)
		assertPreviewHidesHash(t, w.Body.String(), hash)

		var response map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		sid := response["session"].(map[string]any)["id"].(string)
		var session models.ImportSession
		require.NoError(t, tx.Where("uuid = ?", sid).First(&session).Error)
		assert.Contains(t, session.ParsedData, hash)
	})
}

func TestUpload_FileServerOnlyPreviewOmitsBasicAuthHash(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedImportResult(t)
		// A host that cannot be imported, with the file-server warning, takes the 400 preview branch.
		result.Hosts[0].ForwardHost = ""
		result.Hosts[0].ForwardPort = 0
		result.Hosts[0].Warnings = []string{"File server directives not supported"}
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}

		w := gatePost(t, handler, "/api/v1/import/upload", map[string]string{
			"content":  "ba.example.com { file_server }",
			"filename": "test.caddyfile",
		})
		require.Equal(t, http.StatusBadRequest, w.Code)
		assertPreviewHidesHash(t, w.Body.String(), hash)
	})
}

func TestGetPreview_OmitsBasicAuthHash(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedImportResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}
		seedUploadSession(t, handler, "gate-preview", filepath.Join(handler.importDir, "uploads", "gate.caddyfile"))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/import/preview", http.NoBody)
		w := httptest.NewRecorder()
		router := gin.New()
		addAdminMiddleware(router)
		handler.RegisterRoutes(router.Group("/api/v1"))
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		assertPreviewHidesHash(t, w.Body.String(), hash)
	})
}

func TestCommit_CreatesGatedHostFromStoredHash(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		recorder := &recordingProxyHostService{mockProxyHostService: &mockProxyHostService{}}
		handler.proxyHostSvc = recorder

		tmpFile := filepath.Join(handler.importDir, "uploads", "gate-commit.caddyfile")
		require.NoError(t, os.MkdirAll(filepath.Dir(tmpFile), 0o755))                                // #nosec G301
		require.NoError(t, os.WriteFile(tmpFile, []byte("ba.example.com { basic_auth {} }"), 0o644)) // #nosec G306

		result, hash := gatedImportResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}
		seedUploadSession(t, handler, "gate-commit", tmpFile)

		w := gatePost(t, handler, "/api/v1/import/commit", map[string]any{
			"session_uuid": "gate-commit",
			"resolutions":  map[string]string{"ba.example.com": "create"},
			"names":        map[string]string{"ba.example.com": "Gated Site"},
		})
		require.Equal(t, http.StatusOK, w.Code)

		require.Len(t, recorder.created, 1)
		created := recorder.created[0]
		assert.True(t, created.BasicAuthEnabled)
		assert.Equal(t, "alice", created.BasicAuthUsername)
		assert.Equal(t, hash, created.BasicAuthPasswordHash)
	})
}

// previewCaddyfileContent returns the caddyfile_content field of a preview response body.
func previewCaddyfileContent(t *testing.T, body string) string {
	t.Helper()
	var response map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &response))
	content, ok := response["caddyfile_content"].(string)
	require.True(t, ok, "caddyfile_content must be a string")
	return content
}

func TestGetPreview_RedactsHashFromCaddyfileContent(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedImportResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}

		content := "ba.example.com { basic_auth { alice " + hash + " } }"
		uploadPath := filepath.Join(handler.importDir, "uploads", "gate-caddyfile.caddyfile")
		require.NoError(t, os.MkdirAll(filepath.Dir(uploadPath), 0o755))     // #nosec G301
		require.NoError(t, os.WriteFile(uploadPath, []byte(content), 0o644)) // #nosec G306
		seedUploadSession(t, handler, "gate-caddyfile", uploadPath)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/import/preview", http.NoBody)
		w := httptest.NewRecorder()
		router := gin.New()
		addAdminMiddleware(router)
		handler.RegisterRoutes(router.Group("/api/v1"))
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		assertPreviewHidesHash(t, w.Body.String(), hash)
		assert.Equal(t, "ba.example.com { basic_auth { alice [redacted] } }", previewCaddyfileContent(t, w.Body.String()))

		// The stored session keeps the real hash so Commit can still create the gated host.
		var session models.ImportSession
		require.NoError(t, tx.Where("uuid = ?", "gate-caddyfile").First(&session).Error)
		assert.Contains(t, session.ParsedData, hash)
	})
}

func TestGetPreview_TransientRedactsHashFromCaddyfileContent(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, _, mockImport := setupTestHandler(t, tx)
		result, hash := gatedImportResult(t)
		mockImport.importResult = result
		handler.importerservice = &mockImporterAdapter{mockImport}

		mountPath := filepath.Join(t.TempDir(), "mounted.caddyfile")
		require.NoError(t, os.WriteFile(mountPath, []byte("ba.example.com { basic_auth { alice "+hash+" } }"), 0o644)) // #nosec G306
		handler.mountPath = mountPath

		req := httptest.NewRequest(http.MethodGet, "/api/v1/import/preview", http.NoBody)
		w := httptest.NewRecorder()
		router := gin.New()
		addAdminMiddleware(router)
		handler.RegisterRoutes(router.Group("/api/v1"))
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		assertPreviewHidesHash(t, w.Body.String(), hash)
		assert.Equal(t, "ba.example.com { basic_auth { alice [redacted] } }", previewCaddyfileContent(t, w.Body.String()))
	})
}

// gatedRawResult is gatedImportResult with the hash also inside RawJSON, the way an imported Caddy route carries it.
func gatedRawResult(t *testing.T) (result *caddy.ImportResult, hash string) {
	t.Helper()
	result, hash = gatedImportResult(t)
	result.Hosts[0].RawJSON = `{"handle":[{"handler":"authentication","providers":{"http_basic":{"accounts":[{"username":"alice","password":"` +
		hash + `"}],"hash":{"algorithm":"bcrypt"}}}}]}`
	return result, hash
}

// assertPreviewHidesRawHash pins that a preview body carries the hash in neither its bcrypt nor its legacy base64 form.
func assertPreviewHidesRawHash(t *testing.T, body, hash string) {
	t.Helper()
	assert.NotContains(t, body, hash)
	assert.NotContains(t, body, base64.StdEncoding.EncodeToString([]byte(hash)))
	assert.NotContains(t, body, "basic_auth_password_hash")
}

// getImportPreview sends GET /import/preview through the import routes as an administrator.
func getImportPreview(t *testing.T, h *ImportHandler) *httptest.ResponseRecorder {
	t.Helper()
	router := gin.New()
	addAdminMiddleware(router)
	h.RegisterRoutes(router.Group("/api/v1"))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/import/preview", http.NoBody))
	return w
}

func TestImportPreviews_OmitHashInRawJSON(t *testing.T) {
	t.Run("upload", func(t *testing.T) {
		testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
			handler, _, mockImport := setupTestHandler(t, tx)
			result, hash := gatedRawResult(t)
			mockImport.importResult = result
			handler.importerservice = &mockImporterAdapter{mockImport}

			w := gatePost(t, handler, "/api/v1/import/upload", map[string]string{
				"content": "ba.example.com { basic_auth { alice " + hash + " } }", "filename": "test.caddyfile",
			})
			require.Equal(t, http.StatusOK, w.Code)
			assertPreviewHidesRawHash(t, w.Body.String(), hash)
		})
	})

	t.Run("upload refused with a preview", func(t *testing.T) {
		testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
			handler, _, mockImport := setupTestHandler(t, tx)
			result, hash := gatedRawResult(t)
			result.Hosts[0].ForwardHost = ""
			result.Hosts[0].ForwardPort = 0
			result.Hosts[0].Warnings = []string{"File server directives not supported"}
			mockImport.importResult = result
			handler.importerservice = &mockImporterAdapter{mockImport}

			w := gatePost(t, handler, "/api/v1/import/upload", map[string]string{
				"content": "ba.example.com { file_server }", "filename": "test.caddyfile",
			})
			require.Equal(t, http.StatusBadRequest, w.Code)
			assertPreviewHidesRawHash(t, w.Body.String(), hash)
		})
	})

	t.Run("upload multi", func(t *testing.T) {
		testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
			handler, _, mockImport := setupTestHandler(t, tx)
			result, hash := gatedRawResult(t)
			mockImport.importResult = result
			handler.importerservice = &mockImporterAdapter{mockImport}

			w := gatePost(t, handler, "/api/v1/import/upload-multi", map[string]any{
				"files": []map[string]string{{"filename": "Caddyfile", "content": "ba.example.com { basic_auth {} }"}},
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assertPreviewHidesRawHash(t, w.Body.String(), hash)
		})
	})

	t.Run("reloaded session", func(t *testing.T) {
		testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
			handler, _, mockImport := setupTestHandler(t, tx)
			result, hash := gatedRawResult(t)
			mockImport.importResult = result
			handler.importerservice = &mockImporterAdapter{mockImport}
			seedUploadSession(t, handler, "raw-preview", filepath.Join(handler.importDir, "uploads", "raw-preview.caddyfile"))

			w := getImportPreview(t, handler)
			require.Equal(t, http.StatusOK, w.Code)
			assertPreviewHidesRawHash(t, w.Body.String(), hash)
		})
	})

	t.Run("mounted file", func(t *testing.T) {
		testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
			handler, _, mockImport := setupTestHandler(t, tx)
			result, hash := gatedRawResult(t)
			mockImport.importResult = result
			handler.importerservice = &mockImporterAdapter{mockImport}
			mountPath := filepath.Join(handler.importDir, "mounted-raw.caddyfile")
			require.NoError(t, os.WriteFile(mountPath, []byte("ba.example.com { basic_auth {} }"), 0o600))
			handler.mountPath = mountPath

			w := getImportPreview(t, handler)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assertPreviewHidesRawHash(t, w.Body.String(), hash)
		})
	})
}
