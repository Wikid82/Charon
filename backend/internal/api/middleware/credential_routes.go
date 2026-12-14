package middleware

import (
	"maps"
	"net/http"

	"github.com/gin-gonic/gin"
)

// CredentialPolicy says whether an API key may call a route.
type CredentialPolicy string

const (
	// CredentialSessionOnly routes refuse API keys with 403 session_required. Routes that create, reveal or export a
	// credential or secret, change credentials or access control, or touch the whole database are session-only.
	CredentialSessionOnly CredentialPolicy = "session_only"
	// CredentialAPIKeyOK routes accept an API key. Public routes that take no credential are listed here too, with
	// a "public" comment, so the table stays complete.
	CredentialAPIKeyOK CredentialPolicy = "api_key_ok"
)

// credentialRouteClasses classifies every "METHOD full-path template" under /api/v1. The inventory test in
// routes fails when a registered route is missing from this table, or when the table names a route that is no
// longer registered. A route that is missing from the table is session-only, so adding a route never grants keys.
//
// Routes that were not in the approved list but were judged to create, reveal or export a secret are marked
// with "judged" in their comment. Read the judgement before moving one to api_key_ok.
var credentialRouteClasses = map[string]CredentialPolicy{
	// --- Authentication ---------------------------------------------------------------------------------------
	"POST /api/v1/auth/login":                CredentialAPIKeyOK, // public: no credential needed
	"GET /api/v1/auth/status":                CredentialAPIKeyOK, // public: reports session tokens only
	"GET /api/v1/auth/verify":                CredentialAPIKeyOK, // public: gateway check reads the gateway cookie only
	"GET /api/v1/auth/me":                    CredentialAPIKeyOK,
	"GET /api/v1/auth/accessible-hosts":      CredentialAPIKeyOK,
	"GET /api/v1/auth/check-host/:uuid":      CredentialAPIKeyOK,
	"GET /api/v1/auth/host-icons/:uuid":      CredentialAPIKeyOK,
	"POST /api/v1/auth/change-password":      CredentialSessionOnly,
	"POST /api/v1/auth/refresh":              CredentialSessionOnly,
	"POST /api/v1/auth/logout":               CredentialSessionOnly,
	"POST /api/v1/auth/forward-auth/session": CredentialSessionOnly,

	// --- Setup, invites, health and the public OAuth callback -------------------------------------------------
	"GET /api/v1/setup":           CredentialAPIKeyOK, // public: no credential needed
	"POST /api/v1/setup":          CredentialAPIKeyOK, // public: no credential needed
	"GET /api/v1/invite/validate": CredentialAPIKeyOK, // public: invite token only
	"POST /api/v1/invite/accept":  CredentialAPIKeyOK, // public: invite token only
	"GET /api/v1/health":          CredentialAPIKeyOK,
	"HEAD /api/v1/health":         CredentialAPIKeyOK,
	"GET /api/v1/health/db":       CredentialAPIKeyOK,
	"GET /api/v1/backups/remote-targets/oauth/:provider/callback": CredentialAPIKeyOK, // public: single-use OAuth state
	"GET /api/v1/ws/orthrus/connect":                              CredentialAPIKeyOK, // public: authenticates the agent's own token
	"POST /api/v1/emergency/security-reset":                       CredentialAPIKeyOK, // public: emergency reset throttle

	// --- Emergency token management (sits outside the protected group; keys never reach it) -------------------
	"POST /api/v1/emergency/token/generate":    CredentialSessionOnly,
	"GET /api/v1/emergency/token/status":       CredentialSessionOnly,
	"DELETE /api/v1/emergency/token":           CredentialSessionOnly,
	"PATCH /api/v1/emergency/token/expiration": CredentialSessionOnly,

	// --- Profile and users ------------------------------------------------------------------------------------
	"GET /api/v1/user/profile":              CredentialAPIKeyOK,
	"POST /api/v1/user/profile":             CredentialSessionOnly,
	"POST /api/v1/user/api-key":             CredentialSessionOnly,
	"DELETE /api/v1/user/api-key":           CredentialSessionOnly,
	"GET /api/v1/users":                     CredentialAPIKeyOK,
	"POST /api/v1/users":                    CredentialSessionOnly,
	"POST /api/v1/users/invite":             CredentialSessionOnly,
	"POST /api/v1/users/preview-invite-url": CredentialSessionOnly,
	"GET /api/v1/users/:id":                 CredentialAPIKeyOK,
	"PUT /api/v1/users/:id":                 CredentialSessionOnly,
	"DELETE /api/v1/users/:id":              CredentialSessionOnly,
	"PUT /api/v1/users/:id/permissions":     CredentialSessionOnly,
	"POST /api/v1/users/:id/resend-invite":  CredentialSessionOnly,
	"GET /api/v1/audit-logs":                CredentialAPIKeyOK,
	"GET /api/v1/audit-logs/:uuid":          CredentialAPIKeyOK,
	"GET /api/v1/changelog/status":          CredentialAPIKeyOK,
	"GET /api/v1/changelog/all":             CredentialAPIKeyOK,
	"POST /api/v1/changelog/ack":            CredentialAPIKeyOK,
	"POST /api/v1/changelog/opt-in":         CredentialAPIKeyOK,

	// --- Backups ----------------------------------------------------------------------------------------------
	"GET /api/v1/backups":                                        CredentialAPIKeyOK,
	"POST /api/v1/backups":                                       CredentialSessionOnly, // judged: builds an archive of secrets
	"DELETE /api/v1/backups/:filename":                           CredentialAPIKeyOK,
	"GET /api/v1/backups/:filename/download":                     CredentialSessionOnly,
	"POST /api/v1/backups/:filename/restore":                     CredentialSessionOnly,
	"POST /api/v1/backups/:filename/validate":                    CredentialAPIKeyOK,
	"GET /api/v1/backups/jobs/:job_id":                           CredentialAPIKeyOK,
	"GET /api/v1/backups/remote-targets":                         CredentialAPIKeyOK,
	"POST /api/v1/backups/remote-targets":                        CredentialSessionOnly,
	"POST /api/v1/backups/remote-targets/test-draft":             CredentialSessionOnly,
	"PUT /api/v1/backups/remote-targets/:uuid":                   CredentialSessionOnly,
	"DELETE /api/v1/backups/remote-targets/:uuid":                CredentialSessionOnly,
	"POST /api/v1/backups/remote-targets/:uuid/test":             CredentialSessionOnly,
	"POST /api/v1/backups/remote-targets/:uuid/oauth/start":      CredentialSessionOnly,
	"POST /api/v1/backups/remote-targets/:uuid/oauth/disconnect": CredentialSessionOnly,
	"GET /api/v1/backups/settings":                               CredentialAPIKeyOK,
	"PUT /api/v1/backups/settings":                               CredentialSessionOnly,
	"POST /api/v1/backups/upload":                                CredentialSessionOnly,

	// --- Certificates -----------------------------------------------------------------------------------------
	"GET /api/v1/certificates":               CredentialAPIKeyOK,
	"POST /api/v1/certificates":              CredentialSessionOnly, // judged: uploads a private key
	"POST /api/v1/certificates/bulk-delete":  CredentialAPIKeyOK,
	"POST /api/v1/certificates/validate":     CredentialAPIKeyOK,
	"GET /api/v1/certificates/:uuid":         CredentialAPIKeyOK,
	"PUT /api/v1/certificates/:uuid":         CredentialAPIKeyOK,
	"DELETE /api/v1/certificates/:uuid":      CredentialAPIKeyOK,
	"POST /api/v1/certificates/:uuid/export": CredentialSessionOnly, // exports the private key

	// --- Proxy hosts, groups, redirections, access lists, domains, remote servers, themes ---------------------
	"GET /api/v1/proxy-hosts":                 CredentialAPIKeyOK,
	"POST /api/v1/proxy-hosts":                CredentialAPIKeyOK,
	"POST /api/v1/proxy-hosts/test":           CredentialAPIKeyOK,
	"PUT /api/v1/proxy-hosts/bulk-update-acl": CredentialSessionOnly, // judged: changes access control on many hosts

	"PUT /api/v1/proxy-hosts/bulk-update-group":            CredentialAPIKeyOK,
	"PUT /api/v1/proxy-hosts/bulk-update-security-headers": CredentialSessionOnly, // judged: changes security headers on many hosts

	"POST /api/v1/proxy-hosts/:uuid/duplicate": CredentialSessionOnly, // judged: copies a host's full configuration, including raw config and per-user gateway permissions

	"GET /api/v1/proxy-hosts/:uuid":          CredentialAPIKeyOK,
	"PUT /api/v1/proxy-hosts/:uuid":          CredentialAPIKeyOK,
	"DELETE /api/v1/proxy-hosts/:uuid":       CredentialAPIKeyOK,
	"GET /api/v1/proxy-hosts/:uuid/icon":     CredentialAPIKeyOK,
	"PUT /api/v1/proxy-hosts/:uuid/icon":     CredentialAPIKeyOK,
	"POST /api/v1/proxy-hosts/:uuid/icon":    CredentialAPIKeyOK,
	"DELETE /api/v1/proxy-hosts/:uuid/icon":  CredentialAPIKeyOK,
	"GET /api/v1/host-icons/library":         CredentialAPIKeyOK,
	"POST /api/v1/host-icons/link-preview":   CredentialAPIKeyOK,
	"GET /api/v1/proxy-groups":               CredentialAPIKeyOK,
	"POST /api/v1/proxy-groups":              CredentialAPIKeyOK,
	"GET /api/v1/proxy-groups/:uuid":         CredentialAPIKeyOK,
	"PUT /api/v1/proxy-groups/:uuid":         CredentialAPIKeyOK,
	"DELETE /api/v1/proxy-groups/:uuid":      CredentialAPIKeyOK,
	"GET /api/v1/redirection-hosts":          CredentialAPIKeyOK,
	"POST /api/v1/redirection-hosts":         CredentialAPIKeyOK,
	"GET /api/v1/redirection-hosts/:uuid":    CredentialAPIKeyOK,
	"PUT /api/v1/redirection-hosts/:uuid":    CredentialAPIKeyOK,
	"DELETE /api/v1/redirection-hosts/:uuid": CredentialAPIKeyOK,
	"GET /api/v1/access-lists":               CredentialAPIKeyOK,
	"POST /api/v1/access-lists":              CredentialAPIKeyOK,
	"GET /api/v1/access-lists/templates":     CredentialAPIKeyOK,
	"POST /api/v1/access-lists/self-check":   CredentialAPIKeyOK,
	"GET /api/v1/access-lists/:id":           CredentialAPIKeyOK,
	"PUT /api/v1/access-lists/:id":           CredentialAPIKeyOK,
	"DELETE /api/v1/access-lists/:id":        CredentialAPIKeyOK,
	"POST /api/v1/access-lists/:id/test":     CredentialAPIKeyOK,
	"GET /api/v1/domains":                    CredentialAPIKeyOK,
	"POST /api/v1/domains":                   CredentialAPIKeyOK,
	"DELETE /api/v1/domains/:id":             CredentialAPIKeyOK,
	"GET /api/v1/remote-servers":             CredentialAPIKeyOK,
	"POST /api/v1/remote-servers":            CredentialAPIKeyOK,
	"POST /api/v1/remote-servers/test":       CredentialAPIKeyOK,
	"GET /api/v1/remote-servers/:uuid":       CredentialAPIKeyOK,
	"PUT /api/v1/remote-servers/:uuid":       CredentialAPIKeyOK,
	"DELETE /api/v1/remote-servers/:uuid":    CredentialAPIKeyOK,
	"POST /api/v1/remote-servers/:uuid/test": CredentialAPIKeyOK,
	"GET /api/v1/themes":                     CredentialAPIKeyOK,
	"POST /api/v1/themes":                    CredentialAPIKeyOK,
	"PUT /api/v1/themes/:id":                 CredentialAPIKeyOK,
	"DELETE /api/v1/themes/:id":              CredentialAPIKeyOK,
	"GET /api/v1/docker/containers":          CredentialAPIKeyOK,
	"GET /api/v1/docker/status":              CredentialAPIKeyOK,
	"GET /api/v1/feature-flags":              CredentialAPIKeyOK,
	"PUT /api/v1/feature-flags":              CredentialSessionOnly, // judged: settings-level write

	// --- Settings and whole-configuration writes --------------------------------------------------------------
	"GET /api/v1/settings":                  CredentialAPIKeyOK,
	"POST /api/v1/settings":                 CredentialSessionOnly,
	"PATCH /api/v1/settings":                CredentialSessionOnly,
	"PATCH /api/v1/config":                  CredentialSessionOnly, // judged: bulk settings write
	"POST /api/v1/settings/banner":          CredentialSessionOnly,
	"DELETE /api/v1/settings/banner":        CredentialSessionOnly,
	"POST /api/v1/settings/logo":            CredentialSessionOnly,
	"DELETE /api/v1/settings/logo":          CredentialSessionOnly,
	"GET /api/v1/settings/smtp":             CredentialAPIKeyOK,    // returns the password masked
	"POST /api/v1/settings/smtp":            CredentialSessionOnly, // stores the SMTP password
	"POST /api/v1/settings/smtp/test":       CredentialAPIKeyOK,
	"POST /api/v1/settings/smtp/test-email": CredentialAPIKeyOK,
	"POST /api/v1/settings/test-url":        CredentialAPIKeyOK,
	"POST /api/v1/settings/validate-url":    CredentialAPIKeyOK,

	// --- Import (raw Caddy configuration and whole-configuration imports) ------------------------------------
	"GET /api/v1/import/status":          CredentialSessionOnly, // judged: import flow, reads uploaded configuration
	"GET /api/v1/import/preview":         CredentialSessionOnly, // judged: import flow, reads uploaded configuration
	"POST /api/v1/import/upload":         CredentialSessionOnly, // judged: imports raw configuration
	"POST /api/v1/import/upload-multi":   CredentialSessionOnly, // judged: imports raw configuration
	"POST /api/v1/import/detect-imports": CredentialSessionOnly, // judged: imports raw configuration
	"POST /api/v1/import/commit":         CredentialSessionOnly, // judged: creates hosts with raw configuration
	"DELETE /api/v1/import/cancel":       CredentialSessionOnly, // judged: import flow
	"POST /api/v1/import/npm/upload":     CredentialSessionOnly, // judged: imports raw configuration
	"POST /api/v1/import/npm/commit":     CredentialSessionOnly, // judged: creates hosts with raw configuration
	"POST /api/v1/import/npm/cancel":     CredentialSessionOnly, // judged: import flow
	"POST /api/v1/import/json/upload":    CredentialSessionOnly, // judged: imports raw configuration
	"POST /api/v1/import/json/commit":    CredentialSessionOnly, // judged: creates hosts with raw configuration
	"POST /api/v1/import/json/cancel":    CredentialSessionOnly, // judged: import flow

	// --- Security (control plane) -----------------------------------------------------------------------------
	"GET /api/v1/security/status":                     CredentialAPIKeyOK,
	"GET /api/v1/security/config":                     CredentialAPIKeyOK,
	"POST /api/v1/security/config":                    CredentialSessionOnly,
	"PATCH /api/v1/security/acl":                      CredentialSessionOnly,
	"POST /api/v1/security/acl/disable":               CredentialSessionOnly,
	"POST /api/v1/security/acl/enable":                CredentialSessionOnly,
	"POST /api/v1/security/breakglass/generate":       CredentialSessionOnly, // judged: creates a secret
	"POST /api/v1/security/cerberus/disable":          CredentialSessionOnly,
	"POST /api/v1/security/cerberus/enable":           CredentialSessionOnly,
	"PATCH /api/v1/security/crowdsec":                 CredentialSessionOnly,
	"POST /api/v1/security/crowdsec/disable":          CredentialSessionOnly,
	"POST /api/v1/security/crowdsec/enable":           CredentialSessionOnly,
	"GET /api/v1/security/decisions":                  CredentialAPIKeyOK,
	"POST /api/v1/security/decisions":                 CredentialSessionOnly,
	"POST /api/v1/security/disable":                   CredentialSessionOnly,
	"POST /api/v1/security/enable":                    CredentialSessionOnly,
	"GET /api/v1/security/forward-auth":               CredentialAPIKeyOK,
	"PUT /api/v1/security/forward-auth":               CredentialSessionOnly,
	"POST /api/v1/security/geoip/database":            CredentialSessionOnly,
	"DELETE /api/v1/security/geoip/database":          CredentialSessionOnly,
	"POST /api/v1/security/geoip/lookup":              CredentialAPIKeyOK,
	"POST /api/v1/security/geoip/reload":              CredentialSessionOnly,
	"GET /api/v1/security/geoip/status":               CredentialAPIKeyOK,
	"POST /api/v1/security/headers/csp/build":         CredentialAPIKeyOK,
	"POST /api/v1/security/headers/csp/validate":      CredentialAPIKeyOK,
	"GET /api/v1/security/headers/presets":            CredentialAPIKeyOK,
	"POST /api/v1/security/headers/presets/apply":     CredentialSessionOnly,
	"GET /api/v1/security/headers/profiles":           CredentialAPIKeyOK,
	"POST /api/v1/security/headers/profiles":          CredentialSessionOnly,
	"GET /api/v1/security/headers/profiles/:uuid":     CredentialAPIKeyOK,
	"PUT /api/v1/security/headers/profiles/:uuid":     CredentialSessionOnly,
	"DELETE /api/v1/security/headers/profiles/:uuid":  CredentialSessionOnly,
	"POST /api/v1/security/headers/score":             CredentialAPIKeyOK,
	"GET /api/v1/security/login-protection":           CredentialAPIKeyOK,
	"GET /api/v1/security/management-access":          CredentialAPIKeyOK,
	"PUT /api/v1/security/management-access":          CredentialSessionOnly,
	"GET /api/v1/security/notifications/settings":     CredentialAPIKeyOK,
	"PUT /api/v1/security/notifications/settings":     CredentialSessionOnly,
	"GET /api/v1/security/api-rate-limit":             CredentialAPIKeyOK,
	"PUT /api/v1/security/api-rate-limit":             CredentialSessionOnly,
	"GET /api/v1/security/rate-limit/presets":         CredentialAPIKeyOK,
	"PATCH /api/v1/security/rate-limit":               CredentialSessionOnly,
	"POST /api/v1/security/rate-limit/disable":        CredentialSessionOnly,
	"POST /api/v1/security/rate-limit/enable":         CredentialSessionOnly,
	"GET /api/v1/security/rulesets":                   CredentialAPIKeyOK,
	"POST /api/v1/security/rulesets":                  CredentialSessionOnly,
	"DELETE /api/v1/security/rulesets/:id":            CredentialSessionOnly,
	"GET /api/v1/security/trusted-proxies":            CredentialAPIKeyOK,
	"PUT /api/v1/security/trusted-proxies":            CredentialSessionOnly,
	"DELETE /api/v1/security/trusted-proxies":         CredentialSessionOnly,
	"PATCH /api/v1/security/waf":                      CredentialSessionOnly,
	"POST /api/v1/security/waf/disable":               CredentialSessionOnly,
	"POST /api/v1/security/waf/enable":                CredentialSessionOnly,
	"GET /api/v1/security/waf/exclusions":             CredentialAPIKeyOK,
	"POST /api/v1/security/waf/exclusions":            CredentialSessionOnly,
	"DELETE /api/v1/security/waf/exclusions/:rule_id": CredentialSessionOnly,

	// --- CrowdSec administration ------------------------------------------------------------------------------
	"GET /api/v1/admin/crowdsec/acquisition": CredentialAPIKeyOK,
	"PUT /api/v1/admin/crowdsec/acquisition": CredentialSessionOnly, // judged: changes log sources

	"GET /api/v1/admin/crowdsec/alerts": CredentialAPIKeyOK,
	"POST /api/v1/admin/crowdsec/ban":   CredentialSessionOnly, // judged: changes enforcement

	"DELETE /api/v1/admin/crowdsec/ban/*value": CredentialSessionOnly, // judged: changes enforcement

	"GET /api/v1/admin/crowdsec/bouncer":                  CredentialAPIKeyOK,    // returns a masked preview only
	"GET /api/v1/admin/crowdsec/bouncer/key":              CredentialSessionOnly, // reveals the bouncer key
	"POST /api/v1/admin/crowdsec/bouncer/register":        CredentialSessionOnly, // creates a bouncer key
	"POST /api/v1/admin/crowdsec/console/enroll":          CredentialSessionOnly, // creates an enrollment key
	"DELETE /api/v1/admin/crowdsec/console/enrollment":    CredentialSessionOnly,
	"GET /api/v1/admin/crowdsec/console/heartbeat":        CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/console/status":           CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/dashboard/scenarios":      CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/dashboard/summary":        CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/dashboard/timeline":       CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/dashboard/top-ips":        CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/decisions":                CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/decisions/export":         CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/decisions/lapi":           CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/diagnostics/config":       CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/diagnostics/connectivity": CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/export":                   CredentialSessionOnly, // exports the whole configuration
	"POST /api/v1/admin/crowdsec/import":                  CredentialSessionOnly, // judged: whole-configuration write
	"GET /api/v1/admin/crowdsec/file":                     CredentialSessionOnly, // judged: may return notification files with tokens
	"POST /api/v1/admin/crowdsec/file":                    CredentialSessionOnly, // judged: writes secret-bearing config
	"GET /api/v1/admin/crowdsec/files":                    CredentialAPIKeyOK,
	"POST /api/v1/admin/crowdsec/hub-items/restore":       CredentialSessionOnly, // judged: writes hub content

	"GET /api/v1/admin/crowdsec/key-status":     CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/lapi/health":    CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/presets":        CredentialAPIKeyOK,
	"POST /api/v1/admin/crowdsec/presets/apply": CredentialSessionOnly, // judged: changes enforcement

	"GET /api/v1/admin/crowdsec/presets/cache/*slug":  CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/presets/jobs":         CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/presets/jobs/current": CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/presets/jobs/:id":     CredentialAPIKeyOK,
	"DELETE /api/v1/admin/crowdsec/presets/jobs/:id":  CredentialSessionOnly, // judged: cancels a write job

	"POST /api/v1/admin/crowdsec/presets/pull": CredentialSessionOnly, // judged: writes hub content

	"POST /api/v1/admin/crowdsec/start": CredentialSessionOnly, // judged: changes enforcement

	"POST /api/v1/admin/crowdsec/stop": CredentialSessionOnly, // judged: changes enforcement

	"GET /api/v1/admin/crowdsec/status":     CredentialAPIKeyOK,
	"GET /api/v1/admin/crowdsec/whitelist":  CredentialAPIKeyOK,
	"POST /api/v1/admin/crowdsec/whitelist": CredentialSessionOnly, // judged: changes enforcement

	"DELETE /api/v1/admin/crowdsec/whitelist/:uuid": CredentialSessionOnly, // judged: changes enforcement

	// --- Encryption and plugins (encryption-gated) ------------------------------------------------------------
	"GET /api/v1/admin/encryption/status":    CredentialAPIKeyOK,
	"GET /api/v1/admin/encryption/history":   CredentialAPIKeyOK,
	"POST /api/v1/admin/encryption/validate": CredentialAPIKeyOK,
	"POST /api/v1/admin/encryption/rotate":   CredentialSessionOnly,
	"GET /api/v1/admin/plugins":              CredentialAPIKeyOK,
	"GET /api/v1/admin/plugins/:id":          CredentialAPIKeyOK,
	"POST /api/v1/admin/plugins/:id/enable":  CredentialSessionOnly, // code execution: loads or unloads plugin code
	"POST /api/v1/admin/plugins/:id/disable": CredentialSessionOnly, // code execution: unloads plugin code
	"POST /api/v1/admin/plugins/reload":      CredentialSessionOnly, // code execution: reloads plugin code

	// --- DNS providers and credentials (encryption-gated) -----------------------------------------------------
	"GET /api/v1/dns-providers":                    CredentialAPIKeyOK,
	"POST /api/v1/dns-providers":                   CredentialSessionOnly,
	"POST /api/v1/dns-providers/test":              CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/types":              CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/detection-patterns": CredentialAPIKeyOK,
	"POST /api/v1/dns-providers/detect":            CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/:id":                CredentialAPIKeyOK,
	"PUT /api/v1/dns-providers/:id":                CredentialSessionOnly,
	"DELETE /api/v1/dns-providers/:id":             CredentialSessionOnly, // judged: removes stored credentials

	"GET /api/v1/dns-providers/:id/audit-logs":                CredentialAPIKeyOK,
	"POST /api/v1/dns-providers/:id/enable-multi-credentials": CredentialSessionOnly, // judged: changes stored credential set

	"POST /api/v1/dns-providers/:id/test":                   CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/:id/credentials":             CredentialAPIKeyOK,
	"POST /api/v1/dns-providers/:id/credentials":            CredentialSessionOnly,
	"GET /api/v1/dns-providers/:id/credentials/:cred_id":    CredentialAPIKeyOK, // secrets are never returned
	"PUT /api/v1/dns-providers/:id/credentials/:cred_id":    CredentialSessionOnly,
	"DELETE /api/v1/dns-providers/:id/credentials/:cred_id": CredentialSessionOnly, // judged: removes stored credentials

	"POST /api/v1/dns-providers/:id/credentials/:cred_id/test":            CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/:id/manual-challenges":                     CredentialAPIKeyOK,
	"POST /api/v1/dns-providers/:id/manual-challenges":                    CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/:id/manual-challenge/:challengeId":         CredentialAPIKeyOK,
	"DELETE /api/v1/dns-providers/:id/manual-challenge/:challengeId":      CredentialAPIKeyOK,
	"GET /api/v1/dns-providers/:id/manual-challenge/:challengeId/poll":    CredentialAPIKeyOK,
	"POST /api/v1/dns-providers/:id/manual-challenge/:challengeId/verify": CredentialAPIKeyOK,

	// --- Hecate tunnels and sync (encryption-gated) -----------------------------------------------------------
	"GET /api/v1/hecate/status":                                CredentialAPIKeyOK,
	"GET /api/v1/hecate/tunnels":                               CredentialAPIKeyOK,
	"POST /api/v1/hecate/tunnels":                              CredentialSessionOnly, // judged: stores provider credentials
	"GET /api/v1/hecate/tunnels/:uuid":                         CredentialAPIKeyOK,
	"PUT /api/v1/hecate/tunnels/:uuid":                         CredentialSessionOnly, // judged: stores provider credentials
	"DELETE /api/v1/hecate/tunnels/:uuid":                      CredentialAPIKeyOK,
	"GET /api/v1/hecate/tunnels/:uuid/config/cloudflared":      CredentialAPIKeyOK, // references a credentials file path only
	"POST /api/v1/hecate/tunnels/:uuid/start":                  CredentialAPIKeyOK,
	"POST /api/v1/hecate/tunnels/:uuid/stop":                   CredentialAPIKeyOK,
	"POST /api/v1/hecate/tunnels/:uuid/rotate-credentials":     CredentialSessionOnly,
	"GET /api/v1/hecate/cloudflare/tunnels":                    CredentialAPIKeyOK,
	"GET /api/v1/hecate/tailscale/devices":                     CredentialAPIKeyOK,
	"POST /api/v1/hecate/tailscale/sync":                       CredentialAPIKeyOK,
	"GET /api/v1/hecate/zerotier/networks":                     CredentialAPIKeyOK,
	"GET /api/v1/hecate/zerotier/networks/:network_id/members": CredentialAPIKeyOK,
	"GET /api/v1/hecate/netbird/peers":                         CredentialAPIKeyOK,
	"POST /api/v1/hecate/netbird/sync":                         CredentialAPIKeyOK,
	"GET /api/v1/ws/hecate/logs/:uuid":                         CredentialAPIKeyOK,

	// --- Orthrus agents (encryption-gated) --------------------------------------------------------------------
	"GET /api/v1/orthrus/agents":                    CredentialAPIKeyOK,
	"POST /api/v1/orthrus/agents":                   CredentialSessionOnly, // judged: returns a bootstrap auth key
	"GET /api/v1/orthrus/agents/:uuid":              CredentialAPIKeyOK,
	"PATCH /api/v1/orthrus/agents/:uuid":            CredentialAPIKeyOK,
	"POST /api/v1/orthrus/agents/:uuid/revoke":      CredentialSessionOnly,
	"DELETE /api/v1/orthrus/agents/:uuid":           CredentialSessionOnly, // removes the agent and its access
	"POST /api/v1/orthrus/agents/:uuid/rotate-key":  CredentialSessionOnly,
	"GET /api/v1/orthrus/agents/:uuid/proxy-status": CredentialAPIKeyOK,
	"GET /api/v1/orthrus/agents/:uuid/snippets":     CredentialSessionOnly, // judged: admin-only detail; the auth key appears only as a placeholder
	"GET /api/v1/orthrus/local-networks":            CredentialAPIKeyOK,

	// --- Notifications ----------------------------------------------------------------------------------------
	"GET /api/v1/notifications":                                        CredentialAPIKeyOK,
	"GET /api/v1/notifications/alerts":                                 CredentialAPIKeyOK,
	"POST /api/v1/notifications/read-all":                              CredentialAPIKeyOK,
	"POST /api/v1/notifications/:id/read":                              CredentialAPIKeyOK,
	"GET /api/v1/notifications/templates":                              CredentialAPIKeyOK,
	"GET /api/v1/notifications/external-templates":                     CredentialAPIKeyOK,
	"POST /api/v1/notifications/external-templates":                    CredentialAPIKeyOK,
	"POST /api/v1/notifications/external-templates/preview":            CredentialAPIKeyOK,
	"PUT /api/v1/notifications/external-templates/:id":                 CredentialAPIKeyOK,
	"DELETE /api/v1/notifications/external-templates/:id":              CredentialAPIKeyOK,
	"GET /api/v1/notifications/providers":                              CredentialAPIKeyOK,
	"POST /api/v1/notifications/providers":                             CredentialSessionOnly, // stores provider secrets
	"PUT /api/v1/notifications/providers/:id":                          CredentialSessionOnly, // stores provider secrets
	"DELETE /api/v1/notifications/providers/:id":                       CredentialAPIKeyOK,
	"POST /api/v1/notifications/providers/preview":                     CredentialAPIKeyOK,
	"POST /api/v1/notifications/providers/test":                        CredentialAPIKeyOK,
	"POST /api/v1/notifications/providers/webpush/provision":           CredentialSessionOnly, // judged: creates VAPID key material
	"GET /api/v1/notifications/providers/webpush/vapid-public-key":     CredentialAPIKeyOK,
	"GET /api/v1/notifications/providers/webpush/subscriptions":        CredentialAPIKeyOK,
	"POST /api/v1/notifications/providers/webpush/subscriptions":       CredentialSessionOnly, // judged: stores subscription keys
	"DELETE /api/v1/notifications/providers/webpush/subscriptions/:id": CredentialAPIKeyOK,
	"GET /api/v1/notifications/settings/security":                      CredentialAPIKeyOK,
	"PUT /api/v1/notifications/settings/security":                      CredentialSessionOnly, // judged: security settings write

	// --- Stats, logs, system, uptime, websockets --------------------------------------------------------------
	"GET /api/v1/stats/summary":                          CredentialAPIKeyOK,
	"GET /api/v1/stats/requests":                         CredentialAPIKeyOK,
	"GET /api/v1/stats/top-hosts":                        CredentialAPIKeyOK,
	"GET /api/v1/stats/status-distribution":              CredentialAPIKeyOK,
	"GET /api/v1/stats/traffic-volume":                   CredentialAPIKeyOK,
	"GET /api/v1/stats/cert-expiry":                      CredentialAPIKeyOK,
	"GET /api/v1/stats/health":                           CredentialAPIKeyOK,
	"GET /api/v1/stats/ws":                               CredentialAPIKeyOK,
	"GET /api/v1/logs":                                   CredentialAPIKeyOK,
	"GET /api/v1/logs/live":                              CredentialAPIKeyOK,
	"GET /api/v1/logs/:filename":                         CredentialAPIKeyOK,
	"GET /api/v1/logs/:filename/download":                CredentialAPIKeyOK,
	"GET /api/v1/cerberus/logs/ws":                       CredentialAPIKeyOK,
	"GET /api/v1/websocket/connections":                  CredentialAPIKeyOK,
	"GET /api/v1/websocket/stats":                        CredentialAPIKeyOK,
	"GET /api/v1/system/database":                        CredentialAPIKeyOK,
	"POST /api/v1/system/database/optimize-on-restart":   CredentialAPIKeyOK,
	"DELETE /api/v1/system/database/optimize-on-restart": CredentialAPIKeyOK,
	"GET /api/v1/system/my-ip":                           CredentialAPIKeyOK,
	"GET /api/v1/system/permissions":                     CredentialAPIKeyOK,
	"POST /api/v1/system/permissions/repair":             CredentialAPIKeyOK,
	"GET /api/v1/system/updates":                         CredentialAPIKeyOK,
	"POST /api/v1/system/uptime/check":                   CredentialAPIKeyOK,
	"GET /api/v1/uptime/health":                          CredentialAPIKeyOK,
	"GET /api/v1/uptime/monitors":                        CredentialAPIKeyOK,
	"POST /api/v1/uptime/monitors":                       CredentialAPIKeyOK,
	"PUT /api/v1/uptime/monitors/:id":                    CredentialAPIKeyOK,
	"DELETE /api/v1/uptime/monitors/:id":                 CredentialAPIKeyOK,
	"POST /api/v1/uptime/monitors/:id/check":             CredentialAPIKeyOK,
	"GET /api/v1/uptime/monitors/:id/history":            CredentialAPIKeyOK,
	"GET /api/v1/uptime/monitors/summary":                CredentialAPIKeyOK,
	"POST /api/v1/uptime/sync":                           CredentialAPIKeyOK,
}

// CredentialRouteClass returns the policy for a route. Routes missing from the table are session-only.
func CredentialRouteClass(method, fullPath string) CredentialPolicy {
	if policy, ok := credentialRouteClasses[method+" "+fullPath]; ok {
		return policy
	}
	return CredentialSessionOnly
}

// CredentialRouteClasses returns a copy of the credential policy table, for the inventory test.
func CredentialRouteClasses() map[string]CredentialPolicy {
	return maps.Clone(credentialRouteClasses)
}

// EnforceCredentialPolicy refuses an API-key caller on a route whose policy is session-only, with 403
// session_required. Session and unauthenticated callers pass. It is installed right after AuthMiddleware on every
// group that resolves credentials, so each route is checked against the table above.
func EnforceCredentialPolicy() gin.HandlerFunc {
	return func(c *gin.Context) {
		if CallerCredential(c) == CredentialAPIKey && CredentialRouteClass(c.Request.Method, c.FullPath()) != CredentialAPIKeyOK {
			writeSessionRequired(c)
			return
		}
		c.Next()
	}
}

// RefuseAPIKeyCaller answers 403 session_required and reports true when the caller authenticated with an API key.
// Handlers use it for the part of an api_key_ok route that a key may not change, such as one field of a write.
func RefuseAPIKeyCaller(c *gin.Context) bool {
	if CallerCredential(c) != CredentialAPIKey {
		return false
	}
	writeSessionRequired(c)
	return true
}

// writeSessionRequired writes the refusal every session-only check returns. It aborts the request.
func writeSessionRequired(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"error":      "This action requires signing in with a password",
		"error_code": "session_required",
	})
}
