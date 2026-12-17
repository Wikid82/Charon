package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/models"
)

// The tests in this file run each export through the upload and commit routes and read back the stored row, so they
// pin what the created host holds, not what the converter returns.

// TestJSONImportCommit_CharonHostToggles pins that each toggle a Charon export carries reaches the created host. An
// absent key keeps the column default, and an exported value is stored as sent, false included.
func TestJSONImportCommit_CharonHostToggles(t *testing.T) {
	tests := []struct {
		name  string
		edit  func(h *CharonProxyHost)
		check func(t *testing.T, host models.ProxyHost)
	}{
		{
			name: "absent block_exploits lands in Block mode",
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.BlockExploits)
				assert.False(t, host.BlockExploitsMonitor)
			},
		},
		{
			name: "block_exploits true lands in Block mode",
			edit: func(h *CharonProxyHost) { h.BlockExploits = boolPtr(true) },
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.BlockExploits)
				assert.False(t, host.BlockExploitsMonitor)
			},
		},
		{
			name: "block_exploits false lands Off",
			edit: func(h *CharonProxyHost) { h.BlockExploits = boolPtr(false) },
			check: func(t *testing.T, host models.ProxyHost) {
				assert.False(t, host.BlockExploits)
			},
		},
		{
			name: "monitor is preserved",
			edit: func(h *CharonProxyHost) {
				h.BlockExploits = boolPtr(true)
				h.BlockExploitsMonitor = boolPtr(true)
			},
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.BlockExploits)
				assert.True(t, host.BlockExploitsMonitor)
			},
		},
		{
			name: "enabled false lands switched off",
			edit: func(h *CharonProxyHost) { h.Enabled = boolPtr(false) },
			check: func(t *testing.T, host models.ProxyHost) {
				assert.False(t, host.Enabled)
			},
		},
		{
			name: "enabled true lands switched on",
			edit: func(h *CharonProxyHost) { h.Enabled = boolPtr(true) },
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.Enabled)
			},
		},
		{
			name: "http2 hsts and waf false persist",
			edit: func(h *CharonProxyHost) {
				h.HTTP2Support = boolPtr(false)
				h.HSTSEnabled = boolPtr(false)
				h.HSTSSubdomains = boolPtr(false)
				h.WAFDisabled = boolPtr(false)
			},
			check: func(t *testing.T, host models.ProxyHost) {
				assert.False(t, host.HTTP2Support)
				assert.False(t, host.HSTSEnabled)
				assert.False(t, host.HSTSSubdomains)
				assert.False(t, host.WAFDisabled)
			},
		},
		{
			name: "application is carried",
			edit: func(h *CharonProxyHost) { h.Application = "jellyfin" },
			check: func(t *testing.T, host models.ProxyHost) {
				assert.Equal(t, "jellyfin", host.Application)
			},
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupJSONTestDB(t)
			domain := fmt.Sprintf("charon-%d.example", i)
			host := CharonProxyHost{
				UUID:          fmt.Sprintf("uuid-%d", i),
				DomainNames:   domain,
				ForwardScheme: "http",
				ForwardHost:   "192.168.1.100",
				ForwardPort:   8080,
			}
			if tt.edit != nil {
				tt.edit(&host)
			}
			stored := importCharonHostForTest(t, db, CharonExport{Version: "1.0.0", ProxyHosts: []CharonProxyHost{host}}, domain)
			tt.check(t, stored)
		})
	}
}

// TestJSONImportCommit_FalseTogglesPersist commits a Charon export whose host carries false toggles from the raw file,
// so the absent-versus-false distinction comes from the JSON itself.
func TestJSONImportCommit_FalseTogglesPersist(t *testing.T) {
	db := setupJSONTestDB(t)
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })

	content := `{"version":"1.0.0","proxy_hosts":[{
		"uuid":"u-off","domain_names":"off.example","forward_scheme":"http","forward_host":"192.168.1.100",
		"forward_port":8080,"enabled":false,"block_exploits":false,"http2_support":false,
		"hsts_enabled":false,"hsts_subdomains":false,"waf_disabled":false}]}`
	commitRawImportForTest(t, router, "/api/v1/import/json", content)

	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "off.example").First(&host).Error)
	assert.False(t, host.Enabled)
	assert.False(t, host.BlockExploits)
	assert.False(t, host.HTTP2Support)
	assert.False(t, host.HSTSEnabled)
	assert.False(t, host.HSTSSubdomains)
	assert.False(t, host.WAFDisabled)
}

// TestJSONImportCommit_AbsentBlockExploitsLandsInBlock pins that a Charon host with no block_exploits key is created in
// Block mode, with monitor off.
func TestJSONImportCommit_AbsentBlockExploitsLandsInBlock(t *testing.T) {
	db := setupJSONTestDB(t)
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })

	content := `{"version":"1.0.0","proxy_hosts":[{
		"uuid":"u-absent","domain_names":"absent.example","forward_scheme":"http","forward_host":"192.168.1.100",
		"forward_port":8080}]}`
	commitRawImportForTest(t, router, "/api/v1/import/json", content)

	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "absent.example").First(&host).Error)
	assert.True(t, host.BlockExploits)
	assert.False(t, host.BlockExploitsMonitor)
}

// TestNPMImportCommit_HostToggles pins the NPM toggles that have a Charon equivalent. An absent block_exploits key lands
// in Block mode, and an exported false is stored as sent.
func TestNPMImportCommit_HostToggles(t *testing.T) {
	tests := []struct {
		name  string
		extra string // raw JSON members added to the host
		check func(t *testing.T, host models.ProxyHost)
	}{
		{
			name: "absent block_exploits lands in Block mode",
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.BlockExploits)
				assert.False(t, host.BlockExploitsMonitor)
			},
		},
		{
			name:  "block_exploits true lands in Block mode",
			extra: `"block_exploits":true,`,
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.BlockExploits)
			},
		},
		{
			name:  "block_exploits false lands Off",
			extra: `"block_exploits":false,`,
			check: func(t *testing.T, host models.ProxyHost) {
				assert.False(t, host.BlockExploits)
			},
		},
		{
			name:  "enabled http2 and hsts true persist",
			extra: `"enabled":true,"http2_support":true,"hsts_enabled":true,`,
			check: func(t *testing.T, host models.ProxyHost) {
				assert.True(t, host.Enabled)
				assert.True(t, host.HTTP2Support)
				assert.True(t, host.HSTSEnabled)
			},
		},
		{
			name:  "enabled http2 and hsts false persist",
			extra: `"enabled":false,"http2_support":false,"hsts_enabled":false,"hsts_subdomains":false,`,
			check: func(t *testing.T, host models.ProxyHost) {
				assert.False(t, host.Enabled)
				assert.False(t, host.HTTP2Support)
				assert.False(t, host.HSTSEnabled)
				assert.False(t, host.HSTSSubdomains)
			},
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupNPMTestDB(t)
			router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewNPMImportHandler(db).RegisterRoutes(g) })
			domain := fmt.Sprintf("npm-%d.example", i)

			content := fmt.Sprintf(`{"proxy_hosts":[{"id":%d,"domain_names":["%s"],"forward_scheme":"http",
				"forward_host":"192.168.1.100","forward_port":8080,%s"ssl_forced":false}]}`, i+1, domain, tt.extra)
			commitRawImportForTest(t, router, "/api/v1/import/npm", content)

			var host models.ProxyHost
			require.NoError(t, db.Where("domain_names = ?", domain).First(&host).Error)
			tt.check(t, host)
		})
	}
}

// importCharonHostForTest marshals export, commits it through the Charon JSON routes and returns the stored row for domain.
func importCharonHostForTest(t *testing.T, db *gorm.DB, export CharonExport, domain string) models.ProxyHost {
	t.Helper()
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })
	content, err := json.Marshal(export)
	require.NoError(t, err)
	commitRawImportForTest(t, router, "/api/v1/import/json", string(content))

	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", domain).First(&host).Error)
	return host
}

// newImportTestRouter mounts the import routes under /api/v1.
func newImportTestRouter(t *testing.T, db *gorm.DB, register func(g *gin.RouterGroup)) *gin.Engine {
	t.Helper()
	require.NotNil(t, db)
	router := gin.New()
	register(router.Group("/api/v1"))
	return router
}

// commitRawImportForTest uploads content to prefix+"/upload" and commits the preview with no resolutions. The commit
// must create exactly one host.
func commitRawImportForTest(t *testing.T, router *gin.Engine, prefix, content string) {
	t.Helper()
	upload := postImportBody(t, router, prefix+"/upload", map[string]string{"content": content})
	require.Equal(t, http.StatusOK, upload.Code, upload.Body.String())
	var uploaded struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal(upload.Body.Bytes(), &uploaded))
	require.NotEmpty(t, uploaded.Session.ID)

	commit := postImportBody(t, router, prefix+"/commit", map[string]any{
		"session_uuid": uploaded.Session.ID, "resolutions": map[string]string{}, "names": map[string]string{},
	})
	require.Equal(t, http.StatusOK, commit.Code, commit.Body.String())
	assertCreatedOne(t, commit)
}

// assertCreatedOne checks the commit response reports one created host and no errors.
func assertCreatedOne(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	var response struct {
		Created int      `json:"created"`
		Errors  []string `json:"errors"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, 1, response.Created)
	assert.Empty(t, response.Errors)
}

// TestJSONImportCommit_AdvancedConfigIsNotStored commits a Charon host that carries advanced config and checks the
// stored row keeps none of it.
func TestJSONImportCommit_AdvancedConfigIsNotStored(t *testing.T) {
	db := setupJSONTestDB(t)
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })

	content := `{"version":"1.0.0","proxy_hosts":[{
		"uuid":"u-adv","domain_names":"adv.example","forward_scheme":"http","forward_host":"192.168.1.100",
		"forward_port":8080,"advanced_config":"{\"custom\":true}"}]}`
	commitRawImportForTest(t, router, "/api/v1/import/json", content)

	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "adv.example").First(&host).Error)
	assert.Empty(t, host.AdvancedConfig)
}

// TestJSONImportCommit_ApplicationDefaultsToNone pins that an absent application and an unknown one are both stored as
// "none", and that a known one is stored as sent.
func TestJSONImportCommit_ApplicationDefaultsToNone(t *testing.T) {
	db := setupJSONTestDB(t)
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })

	hosts := map[string]string{
		"absent.example":  ``,
		"unknown.example": `"application":"bogus",`,
		"plex.example":    `"application":"plex",`,
	}
	for domain, extra := range hosts {
		content := fmt.Sprintf(`{"version":"1.0.0","proxy_hosts":[{"uuid":"u-%s","domain_names":"%s",
			"forward_scheme":"http","forward_host":"192.168.1.100","forward_port":8080,%s"ssl_forced":false}]}`,
			domain, domain, extra)
		commitRawImportForTest(t, router, "/api/v1/import/json", content)
	}

	want := map[string]string{"absent.example": "none", "unknown.example": "none", "plex.example": "plex"}
	for domain, app := range want {
		var host models.ProxyHost
		require.NoError(t, db.Where("domain_names = ?", domain).First(&host).Error)
		assert.Equal(t, app, host.Application, domain)
	}
}

// TestJSONImportHandler_PreviewWarnings pins the preview warnings each converter adds for switched-off settings, an
// unrecognised application and advanced config, and that a host with none of them has no warnings.
func TestJSONImportHandler_PreviewWarnings(t *testing.T) {
	db := setupJSONTestDB(t)
	handler := NewJSONImportHandler(db)

	charon := handler.convertCharonToImportResult(CharonExport{ProxyHosts: []CharonProxyHost{
		charonToggleHostForTest("off.example", func(h *CharonProxyHost) {
			h.Enabled = boolPtr(false)
			h.BlockExploits = boolPtr(false)
			h.WAFDisabled = boolPtr(true)
			h.Application = "bogus"
			h.AdvancedConfig = "proxy_set_header X-A b;"
		}),
		charonToggleHostForTest("clean.example", nil),
	}})
	require.Len(t, charon.Hosts, 2)
	assert.ElementsMatch(t, []string{
		"Host is switched off in the file",
		"Request filter is off in the file",
		"WAF is off in the file",
		"Application is not recognised and is not imported",
		"Advanced config is not imported",
	}, charon.Hosts[0].Warnings)
	assert.Empty(t, charon.Hosts[1].Warnings)

	npm := NewNPMImportHandler(db).convertNPMToImportResult(NPMExport{ProxyHosts: []NPMProxyHost{{
		ID: 1, DomainNames: []string{"npm.example"}, ForwardHost: "192.168.1.100", ForwardPort: 8080,
		Enabled: boolPtr(false), BlockExploits: boolPtr(false),
	}}})
	require.Len(t, npm.Hosts, 1)
	assert.ElementsMatch(t, []string{"Host is switched off in the file", "Request filter is off in the file"}, npm.Hosts[0].Warnings)
}

// charonToggleHostForTest returns a Charon export host for domain with the caller's edits applied.
func charonToggleHostForTest(domain string, edit func(h *CharonProxyHost)) CharonProxyHost {
	h := CharonProxyHost{
		UUID: "uuid-" + domain, DomainNames: domain, ForwardScheme: "http", ForwardHost: "192.168.1.100", ForwardPort: 8080,
	}
	if edit != nil {
		edit(&h)
	}
	return h
}

// TestNPMImportCommit_FallbackThroughJSONRoute commits an NPM export posted to the Charon JSON routes, which fall back
// to the NPM format, and checks the true and false switches it carries.
func TestNPMImportCommit_FallbackThroughJSONRoute(t *testing.T) {
	db := setupJSONTestDB(t)
	router := newImportTestRouter(t, db, func(g *gin.RouterGroup) { NewJSONImportHandler(db).RegisterRoutes(g) })

	content := `{"proxy_hosts":[{"id":9,"domain_names":["npm-fallback.example"],"forward_scheme":"http",
		"forward_host":"192.168.1.100","forward_port":8080,"enabled":true,"http2_support":true,
		"hsts_enabled":true,"block_exploits":false}]}`
	commitRawImportForTest(t, router, "/api/v1/import/json", content)

	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "npm-fallback.example").First(&host).Error)
	assert.True(t, host.Enabled)
	assert.True(t, host.HTTP2Support)
	assert.True(t, host.HSTSEnabled)
	assert.False(t, host.BlockExploits)
}

// TestCommitImportedHosts_PromptNotImportedOverridesEnabledTrue pins that a host whose password prompt could not be
// imported is created switched off even when the file says enabled, and that the enabled key is sent.
func TestCommitImportedHosts_PromptNotImportedOverridesEnabledTrue(t *testing.T) {
	svc := &commitFakeService{}
	c, _ := newCommitTestContext(t)
	host := parsedHost("prompt.example.com", "a")
	host.PromptNotImported = true
	host.Toggles = caddy.HostToggles{Enabled: boolPtr(true)}

	res, ok := commitImportedHosts(c, svc, []caddy.ParsedHost{host}, nil, nil)

	require.True(t, ok)
	require.Equal(t, 1, res.Created)
	require.Len(t, svc.created, 1)
	assert.False(t, svc.created[0].Enabled)
	assert.Contains(t, svc.createdSent["prompt.example.com"], "enabled")
}
