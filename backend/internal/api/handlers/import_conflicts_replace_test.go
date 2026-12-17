package handlers

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

// conflictDetailFor returns the detail entry of one imported domain that overlaps existing.
func conflictDetailFor(t *testing.T, existing models.ProxyHost, imported caddy.ParsedHost) gin.H {
	t.Helper()
	_, details := detectImportConflicts([]models.ProxyHost{existing}, []caddy.ParsedHost{imported})
	require.Contains(t, details, imported.DomainNames)
	return details[imported.DomainNames]
}

func TestDetectImportConflicts_ExistingAndImportedDetailKeys(t *testing.T) {
	existing := models.ProxyHost{ID: 1, Name: "App", DomainNames: "app.example.com", ForwardHost: "old", ForwardPort: 80, Enabled: true, BasicAuthEnabled: true, AccessListID: ptrUint(4)}
	d := conflictDetailFor(t, existing, caddy.ParsedHost{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080})

	stored := d["existing"].(gin.H)
	assert.Equal(t, "App", stored["name"])
	assert.Equal(t, true, stored["basic_auth_enabled"])
	assert.Equal(t, true, stored["access_list_enabled"])
	assert.Equal(t, false, stored["forward_auth_enabled"])
	imported := d["imported"].(gin.H)
	assert.Equal(t, false, imported["basic_auth_enabled"])
	assert.Equal(t, []string{}, d["protection_changes"], "no prompt in the file changes no protection")
	assert.NotContains(t, d, "shared_with", "shared_with is omitted when no other import shares the host")
}

func TestDetectImportConflicts_ProtectionChangeCodes(t *testing.T) {
	withPrompt := caddy.ParsedHost{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 80, BasicAuthEnabled: true, BasicAuthUsername: "alice", BasicAuthPasswordHash: "$2a$10$x"}
	withoutPrompt := caddy.ParsedHost{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 80}
	cases := []struct {
		name     string
		existing models.ProxyHost
		imported caddy.ParsedHost
		want     []string
	}{
		{name: "prompt added", existing: models.ProxyHost{ID: 1, DomainNames: "app.example.com"}, imported: withPrompt, want: []string{"basic_auth_added"}},
		{name: "prompt replaced", existing: models.ProxyHost{ID: 1, DomainNames: "app.example.com", BasicAuthEnabled: true}, imported: withPrompt, want: []string{"basic_auth_replaced"}},
		{name: "sign-in wins", existing: models.ProxyHost{ID: 1, DomainNames: "app.example.com", ForwardAuthEnabled: true}, imported: withPrompt, want: []string{"basic_auth_not_applied_sign_in"}},
		{name: "no prompt in file", existing: models.ProxyHost{ID: 1, DomainNames: "app.example.com", BasicAuthEnabled: true}, imported: withoutPrompt, want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := conflictDetailFor(t, tc.existing, tc.imported)
			assert.Equal(t, tc.want, d["protection_changes"])
		})
	}
}

func TestDetectImportConflicts_SharedWithNamesTheOtherImportsOnTheSameHost(t *testing.T) {
	existing := []models.ProxyHost{
		{ID: 1, DomainNames: "a.example.com, b.example.com"},
		{ID: 2, DomainNames: "c.example.com"},
	}
	imported := []caddy.ParsedHost{
		{DomainNames: "a.example.com", ForwardHost: "x", ForwardPort: 80},
		{DomainNames: "b.example.com", ForwardHost: "y", ForwardPort: 80},
		{DomainNames: "c.example.com", ForwardHost: "z", ForwardPort: 80},
	}

	_, details := detectImportConflicts(existing, imported)

	assert.Equal(t, []string{"b.example.com"}, details["a.example.com"]["shared_with"])
	assert.Equal(t, []string{"a.example.com"}, details["b.example.com"]["shared_with"])
	assert.NotContains(t, details["c.example.com"], "shared_with")
}

func TestGetPreview_DBSessionCarriesConflictDetailsAndKeepsStoredData(t *testing.T) {
	testutil.WithTx(t, setupImportTestDB(t), func(tx *gorm.DB) {
		handler, svc, mockImport := setupTestHandler(t, tx)
		mockImport.importResult = &caddy.ImportResult{Hosts: []caddy.ParsedHost{
			{DomainNames: "app.example.com", ForwardScheme: "http", ForwardHost: "new", ForwardPort: 8080},
		}}
		handler.importerservice = &mockImporterAdapter{mockImport}
		svc.listResult = []models.ProxyHost{{ID: 3, Name: "App", DomainNames: "app.example.com", ForwardHost: "old", ForwardPort: 80}}
		seedUploadSession(t, handler, "conflict-preview", filepath.Join(handler.importDir, "uploads", "conflict.caddyfile"))
		var before models.ImportSession
		require.NoError(t, tx.Where("uuid = ?", "conflict-preview").First(&before).Error)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/import/preview", http.NoBody)
		w := httptest.NewRecorder()
		router := gin.New()
		addAdminMiddleware(router)
		handler.RegisterRoutes(router.Group("/api/v1"))
		router.ServeHTTP(w, req)

		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), `"conflict_details"`)
		assert.Contains(t, w.Body.String(), `"app.example.com"`)
		var after models.ImportSession
		require.NoError(t, tx.Where("uuid = ?", "conflict-preview").First(&after).Error)
		assert.Equal(t, "reviewing", after.Status)
		assert.Equal(t, before.ParsedData, after.ParsedData, "marking the session reviewing leaves the stored data as it is")
	})
}
