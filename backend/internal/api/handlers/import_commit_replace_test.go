package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

func TestCommitImportedHosts_ReplaceSendsTheImportedUpstreamAndNameOnly(t *testing.T) {
	existing := models.ProxyHost{ID: 7, UUID: "existing-uuid", DomainNames: "app.example.com"}
	svc := &commitFakeService{hosts: []models.ProxyHost{existing}}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")},
		map[string]string{"app.example.com": "overwrite"}, nil)

	require.True(t, ok)
	assert.Equal(t, 1, res.Updated)
	require.Len(t, svc.overwritten, 1)
	assert.Equal(t, existing.ID, svc.overwritten[0].id)
	assert.Equal(t, "a", svc.overwritten[0].upd.ForwardHost)
	assert.Empty(t, svc.overwritten[0].upd.Name, "no name entered keeps the stored name")
	assert.Nil(t, svc.overwritten[0].upd.BasicAuth, "a file without a prompt sends no prompt")
	assert.Empty(t, svc.created)
}

func TestCommitImportedHosts_ReplaceSendsTheEnteredNameAndThePrompt(t *testing.T) {
	existing := models.ProxyHost{ID: 7, UUID: "existing-uuid", DomainNames: "app.example.com"}
	svc := &commitFakeService{hosts: []models.ProxyHost{existing}}
	c, _ := newCommitTestContext(t)
	host := parsedHost("app.example.com", "a")
	host.BasicAuthEnabled = true
	host.BasicAuthUsername = "alice"
	host.BasicAuthPasswordHash = "$2a$10$hash"

	_, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{host},
		map[string]string{"app.example.com": "overwrite"}, map[string]string{"app.example.com": "Renamed"})

	require.True(t, ok)
	require.Len(t, svc.overwritten, 1)
	assert.Equal(t, "Renamed", svc.overwritten[0].upd.Name)
	require.NotNil(t, svc.overwritten[0].upd.BasicAuth)
	assert.Equal(t, services.ImportedBasicAuth{Username: "alice", PasswordHash: "$2a$10$hash"}, *svc.overwritten[0].upd.BasicAuth)
}

func TestCommitImportedHosts_ReplaceReportsAChangedHostPerHost(t *testing.T) {
	existing := models.ProxyHost{ID: 7, UUID: "existing-uuid", DomainNames: "app.example.com"}
	svc := &commitFakeService{hosts: []models.ProxyHost{existing}, overwriteErr: services.ErrImportHostChanged}
	c, _ := newCommitTestContext(t)

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{parsedHost("app.example.com", "a")},
		map[string]string{"app.example.com": "overwrite"}, nil)

	require.True(t, ok)
	assert.Equal(t, 0, res.Updated)
	assert.Equal(t, []string{"app.example.com: This host changed during the import. Run the import again."}, res.Errors)
}

func TestImportCommit_ReplaceKeepsTheStoredSettingsAndName(t *testing.T) {
	db := setupJSONTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.AccessList{}))
	require.NoError(t, db.Create(&models.AccessList{ID: 9, UUID: "acl-keep", Name: "keep-acl", Type: "whitelist", Enabled: true}).Error)
	orig := models.ProxyHost{
		UUID: "keep-uuid", DomainNames: "replace.example.com", Name: "App", ForwardScheme: "http",
		ForwardHost: "old", ForwardPort: 80, BlockExploits: true, AccessListID: ptrUint(9),
	}
	require.NoError(t, db.Create(&orig).Error)
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", orig.ID).Update("enabled", false).Error)
	router := adminRouter(func(r *gin.Engine) {
		NewJSONImportHandler(db).RegisterRoutes(r.Group("/api/v1"))
	})
	charonContent := `{"version":"1.0.0","proxy_hosts":[{"uuid":"n1","domain_names":"replace.example.com","forward_scheme":"http","forward_host":"new","forward_port":8080,"enabled":true}]}`

	resp := uploadThenOverwriteCommit(t, router, "/api/v1/import/json/upload", "/api/v1/import/json/commit", charonContent, "replace.example.com")

	assert.Equal(t, float64(1), resp["updated"])
	var hosts []models.ProxyHost
	require.NoError(t, db.Find(&hosts).Error)
	require.Len(t, hosts, 1)
	assert.Equal(t, "new", hosts[0].ForwardHost)
	assert.Equal(t, "App", hosts[0].Name, "the stored name is kept when none is entered")
	assert.False(t, hosts[0].Enabled, "the stored switched-off state is kept")
	assert.True(t, hosts[0].BlockExploits)
	require.NotNil(t, hosts[0].AccessListID)
	assert.Equal(t, uint(9), *hosts[0].AccessListID)
}

func TestUploadMulti_ReturnsConflictDetailsForAnOverlappingHost(t *testing.T) {
	db := setupImportCoverageTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ImportSession{}, &models.ProxyHost{}, &models.Location{}))
	require.NoError(t, db.Create(&models.ProxyHost{UUID: "multi-existing", Name: "App", DomainNames: "app.example.com", ForwardHost: "old", ForwardPort: 80, Enabled: true}).Error)
	mockSvc := new(MockImporterService)
	mockSvc.On("ImportFile", mock.AnythingOfType("string")).Return(&caddy.ImportResult{
		Hosts: []caddy.ParsedHost{{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "app", ForwardPort: 80}},
	}, nil)
	h := NewImportHandler(db, "caddy", "/tmp", "/tmp")
	h.importerservice = mockSvc
	h.importDir = t.TempDir()
	router := adminRouter(func(r *gin.Engine) { r.POST("/upload-multi", h.UploadMulti) })

	raw, err := json.Marshal(map[string]any{"files": []map[string]string{{"filename": "Caddyfile", "content": "app.example.com { reverse_proxy app:80 }"}}})
	require.NoError(t, err)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/upload-multi", bytes.NewBuffer(raw)))

	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	details, ok := resp["conflict_details"].(map[string]any)
	require.True(t, ok, "the multi-file answer carries the conflict details")
	assert.Contains(t, details, "app.example.com")
}
