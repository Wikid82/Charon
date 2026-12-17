package routes

import (
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/config"
)

// inventoryEncryptionKey enables the encryption-gated routes (DNS providers, Hecate, Orthrus, plugins) so the
// inventory covers every route Register mounts under /api/v1.
const inventoryEncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

func registeredAPIRoutes(t *testing.T) map[string]bool {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	db, err := gorm.Open(sqlite.Open(isolatedMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	cfg := testConfig(t, config.Config{JWTSecret: "test-secret", EncryptionKey: inventoryEncryptionKey})
	RegisterForTest(t, router, db, cfg)
	// The import routes are mounted outside Register (cmd/api), so the inventory mounts them too.
	t.Cleanup(RegisterImportHandler(router, db, cfg, "echo", t.TempDir(), "/import/Caddyfile", middleware.NewBrowserOriginGuard(nil), nil).Close)

	out := make(map[string]bool)
	for _, route := range router.Routes() {
		if strings.HasPrefix(route.Path, "/api/v1/") {
			out[route.Method+" "+route.Path] = true
		}
	}
	return out
}

// TestCredentialRouteInventory_EveryRouteClassified fails when a registered /api/v1 route has no credential policy
// (it would be session-only by default, which must be a decision and not an accident) and when the policy table
// names a route that is no longer registered.
func TestCredentialRouteInventory_EveryRouteClassified(t *testing.T) {
	registered := registeredAPIRoutes(t)
	classes := middleware.CredentialRouteClasses()

	require.NotEmpty(t, registered)
	for key := range registered {
		_, ok := classes[key]
		assert.True(t, ok, "route %s has no entry in middleware/credential_routes.go", key)
	}
	for key := range classes {
		assert.True(t, registered[key], "credential policy lists %s, which Register does not mount", key)
	}
}

// TestCredentialRouteInventory_SessionOnlyDecisions pins the routes that API keys must never reach: the baseline
// credential-management and whole-database routes, the routes the owner approved as session-only (Q3), and the
// routes that create, reveal or export a credential or secret.
func TestCredentialRouteInventory_SessionOnlyDecisions(t *testing.T) {
	sessionOnly := []string{
		// Baseline.
		"POST /api/v1/auth/change-password",
		"POST /api/v1/auth/refresh",
		"POST /api/v1/auth/logout",
		"POST /api/v1/auth/forward-auth/session",
		"POST /api/v1/user/profile",
		"POST /api/v1/user/api-key",
		"DELETE /api/v1/user/api-key",
		"POST /api/v1/users",
		"PUT /api/v1/users/:id",
		"DELETE /api/v1/users/:id",
		"POST /api/v1/users/invite",
		"POST /api/v1/users/preview-invite-url",
		"PUT /api/v1/users/:id/permissions",
		"POST /api/v1/users/:id/resend-invite",
		"POST /api/v1/admin/encryption/rotate",
		"POST /api/v1/emergency/token/generate",
		"DELETE /api/v1/emergency/token",
		"PATCH /api/v1/emergency/token/expiration",
		"GET /api/v1/backups/:filename/download",
		"POST /api/v1/backups/:filename/restore",
		"POST /api/v1/backups/upload",
		// Q3: /security writes.
		"PATCH /api/v1/security/acl",
		"PUT /api/v1/security/forward-auth",
		"PATCH /api/v1/security/rate-limit",
		"PUT /api/v1/security/api-rate-limit",
		"POST /api/v1/security/config",
		"POST /api/v1/security/decisions",
		"PUT /api/v1/security/management-access",
		"PUT /api/v1/security/trusted-proxies",
		"POST /api/v1/security/waf/exclusions",
		// Q3: /settings writes.
		"PATCH /api/v1/settings",
		"POST /api/v1/settings",
		"POST /api/v1/settings/logo",
		"PATCH /api/v1/config",
		// Q3: backup remote targets, OAuth and backup settings.
		"POST /api/v1/backups/remote-targets",
		"PUT /api/v1/backups/remote-targets/:uuid",
		"DELETE /api/v1/backups/remote-targets/:uuid",
		"POST /api/v1/backups/remote-targets/test-draft",
		"POST /api/v1/backups/remote-targets/:uuid/test",
		"POST /api/v1/backups/remote-targets/:uuid/oauth/start",
		"POST /api/v1/backups/remote-targets/:uuid/oauth/disconnect",
		"PUT /api/v1/backups/settings",
		// Creates, reveals or exports a credential or secret.
		"POST /api/v1/backups",
		"POST /api/v1/certificates",
		"POST /api/v1/certificates/:uuid/export",
		"POST /api/v1/security/breakglass/generate",
		"GET /api/v1/admin/crowdsec/bouncer/key",
		"POST /api/v1/admin/crowdsec/bouncer/register",
		"POST /api/v1/admin/crowdsec/console/enroll",
		"GET /api/v1/admin/crowdsec/export",
		"POST /api/v1/dns-providers",
		"PUT /api/v1/dns-providers/:id",
		"POST /api/v1/dns-providers/:id/credentials",
		"PUT /api/v1/dns-providers/:id/credentials/:cred_id",
		"POST /api/v1/notifications/providers",
		"PUT /api/v1/notifications/providers/:id",
		"POST /api/v1/notifications/providers/webpush/provision",
		"POST /api/v1/orthrus/agents",
		"POST /api/v1/orthrus/agents/:uuid/rotate-key",
		"GET /api/v1/orthrus/agents/:uuid/snippets",
		"POST /api/v1/admin/plugins/:id/enable",
		"POST /api/v1/admin/plugins/:id/disable",
		"POST /api/v1/admin/plugins/reload",
		"POST /api/v1/hecate/tunnels",
		"POST /api/v1/admin/crowdsec/ban",
		"DELETE /api/v1/admin/crowdsec/ban/*value",
		"PUT /api/v1/admin/crowdsec/acquisition",
		"POST /api/v1/admin/crowdsec/start",
		"POST /api/v1/admin/crowdsec/stop",
		"POST /api/v1/admin/crowdsec/whitelist",
		"DELETE /api/v1/admin/crowdsec/whitelist/:uuid",
		"POST /api/v1/admin/crowdsec/presets/apply",
		"POST /api/v1/admin/crowdsec/presets/pull",
		"DELETE /api/v1/admin/crowdsec/presets/jobs/:id",
		"POST /api/v1/admin/crowdsec/hub-items/restore",
		"PUT /api/v1/proxy-hosts/bulk-update-acl",
		"PUT /api/v1/proxy-hosts/bulk-update-security-headers",
		"POST /api/v1/proxy-hosts/:uuid/duplicate",
		"DELETE /api/v1/dns-providers/:id",
		"POST /api/v1/dns-providers/:id/enable-multi-credentials",
		"DELETE /api/v1/dns-providers/:id/credentials/:cred_id",
		"POST /api/v1/import/upload",
		"POST /api/v1/import/commit",
		"POST /api/v1/import/npm/commit",
		"POST /api/v1/import/json/commit",
	}

	classes := middleware.CredentialRouteClasses()
	registered := registeredAPIRoutes(t)
	for _, key := range sessionOnly {
		require.True(t, registered[key], "%s is expected to be mounted", key)
		assert.Equal(t, middleware.CredentialSessionOnly, classes[key], "%s must stay session-only", key)
	}
}

// TestCredentialRouteInventory_PublicRoutesOpen checks that the routes that take no credential are explicitly open,
// so a key neither needs nor gains anything there.
func TestCredentialRouteInventory_PublicRoutesOpen(t *testing.T) {
	public := []string{
		"POST /api/v1/auth/login",
		"GET /api/v1/auth/verify",
		"GET /api/v1/auth/status",
		"GET /api/v1/health",
		"GET /api/v1/setup",
		"POST /api/v1/setup",
		"GET /api/v1/invite/validate",
		"POST /api/v1/invite/accept",
		"POST /api/v1/emergency/security-reset",
		"GET /api/v1/backups/remote-targets/oauth/:provider/callback",
	}

	classes := middleware.CredentialRouteClasses()
	for _, key := range public {
		assert.Equal(t, middleware.CredentialAPIKeyOK, classes[key], "%s is public and must be listed as open", key)
	}
}
