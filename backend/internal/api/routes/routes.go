// Package routes defines the API route registration and wiring.
package routes

import (
	"context"
	"fmt"
	"github.com/styxworks/charon/backend/internal/security"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/alerts"
	"github.com/styxworks/charon/backend/internal/api/handlers"
	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/caddy"
	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/changelog"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/crowdsec"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/dbmaint"
	"github.com/styxworks/charon/backend/internal/geoip"
	"github.com/styxworks/charon/backend/internal/hecate"
	cfprovider "github.com/styxworks/charon/backend/internal/hecate/providers/cloudflare"
	nbprovider "github.com/styxworks/charon/backend/internal/hecate/providers/netbird"
	tsprovider "github.com/styxworks/charon/backend/internal/hecate/providers/tailscale"
	ztprovider "github.com/styxworks/charon/backend/internal/hecate/providers/zerotier"
	"github.com/styxworks/charon/backend/internal/hosticon"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/metrics"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/orthrus"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
	"github.com/styxworks/charon/backend/internal/version"

	// Import custom DNS providers to register them
	_ "github.com/styxworks/charon/backend/pkg/dnsprovider/custom"
)

// caddyBootstrapper is the subset of *caddy.Manager needed for the initial config sync.
type caddyBootstrapper interface {
	Ping(ctx context.Context) error
	ApplyConfig(ctx context.Context) error
}

// applyInitialCaddyConfig waits for Caddy to respond (up to timeout), then applies the
// stored configuration. It returns early, without applying, if ctx is cancelled.
//
// onDone (may be nil) is called exactly once on every exit path: true when the
// configuration was applied, false on timeout, cancellation or an apply error.
// The database maintenance gate uses it as its "config applied" readiness
// signal, so it must never be skipped.
func applyInitialCaddyConfig(ctx context.Context, mgr caddyBootstrapper, timeout, interval time.Duration, onDone func(applied bool)) {
	applied := false
	defer func() {
		if onDone != nil {
			onDone(applied)
		}
	}()

	deadline := time.After(timeout)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline:
			logger.Log().Warn("Timeout waiting for Caddy to be ready")
			return
		case <-ticker.C:
			if err := mgr.Ping(ctx); err != nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			if err := mgr.ApplyConfig(ctx); err != nil {
				logger.Log().WithError(err).Error("Failed to apply initial Caddy config")
			} else {
				applied = true
				logger.Log().Info("Successfully applied initial Caddy config")
			}
			return
		}
	}
}

type uptimeBootstrapService interface {
	CleanupStaleFailureCounts() error
	SyncMonitors() error
	ReportRefusedMonitors()
}

func runInitialUptimeBootstrap(enabled bool, uptimeService uptimeBootstrapService, logWarn, logError func(error, string)) {
	if !enabled {
		return
	}

	if err := uptimeService.CleanupStaleFailureCounts(); err != nil && logWarn != nil {
		logWarn(err, "Failed to cleanup stale failure counts")
	}

	if err := uptimeService.SyncMonitors(); err != nil && logError != nil {
		logError(err, "Failed to sync monitors")
	}

	// Monitors whose stored destination the policy refuses are named once, here.
	uptimeService.ReportRefusedMonitors()

	// No initial CheckAll() — the per-monitor scheduler's jittered cold-start
	// backfill (60s window) covers the "no blind window on boot" goal
	// (spec §3.1.5).
}

// sealStoredSecrets moves stored notification, mail and Web Push credentials under the encryption key. It runs at
// start-up and as a restore fix-up, so a backup taken before the credentials were sealed is sealed on restore.
func sealStoredSecrets(ctx context.Context, db *gorm.DB, cipher crypto.VersionedCipher) error {
	_, err := services.SealStoredSecrets(ctx, db, cipher)
	return err
}

// namedRestoreFixup is a data fix-up registered with the backup service under a name.
type namedRestoreFixup struct {
	name string
	run  func(ctx context.Context, db *gorm.DB) error
}

// credentialRestoreFixups lists the fix-ups for stored credentials, in the order they run after a live restore.
// A backup taken before the credentials were sealed, or with an enrollment copy, is corrected on restore.
func credentialRestoreFixups(secrets crypto.VersionedCipher) []namedRestoreFixup {
	return []namedRestoreFixup{
		{name: "stored_secrets", run: func(ctx context.Context, db *gorm.DB) error { return sealStoredSecrets(ctx, db, secrets) }},
		{name: "console_enrollment_key", run: clearConsoleEnrollmentKeys},
	}
}

// attachMailService gives the settings and user handlers the one shared mail service.
func attachMailService(mail *services.MailService, settings *handlers.SettingsHandler, users *handlers.UserHandler) {
	settings.MailService = mail
	users.MailService = mail
}

// clearConsoleEnrollmentKeys removes the enrollment key copies that earlier releases kept. It runs at start-up and as
// a restore fix-up.
func clearConsoleEnrollmentKeys(ctx context.Context, db *gorm.DB) error {
	_, err := crowdsec.ClearStoredEnrollKeys(ctx, db)
	return err
}

// clearApplyErrorText is the one-time clearing of stored proxy apply messages, used at start-up and as a restore fix-up.
func clearApplyErrorText(ctx context.Context, db *gorm.DB) error {
	_, err := services.ClearStoredApplyErrorText(ctx, db)
	return err
}

// migrateViewerToPassthrough renames any legacy "viewer" roles to "passthrough".
func migrateViewerToPassthrough(db *gorm.DB) {
	result := db.Model(&models.User{}).Where("role = ?", "viewer").Update("role", string(models.RolePassthrough))
	if result.RowsAffected > 0 {
		logger.Log().WithField("count", result.RowsAffected).Info("Migrated viewer roles to passthrough")
	}
}

// cleanInvalidLetsEncryptCertAssignments nulls out certificate_id on any row
// of table T that has been manually pinned to a Let's Encrypt-provisioned
// certificate — those certs are auto-managed by Caddy and must never be
// assigned via certificate_id. ProxyHost and RedirectionHost share the exact
// same CertificateID FK shape (see
// docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md §7),
// so this sweep is written once and applied to both tables instead of
// duplicating the query/update per model.
func cleanInvalidLetsEncryptCertAssignments[T any](db *gorm.DB, tableName string, domainNamesOf func(T) string) {
	var rows []T
	joinClause := fmt.Sprintf("LEFT JOIN ssl_certificates ON %s.certificate_id = ssl_certificates.id", tableName)
	if err := db.Joins(joinClause).
		Where("ssl_certificates.provider = ?", "letsencrypt").
		Find(&rows).Error; err != nil {
		return
	}
	for i := range rows {
		row := rows[i]
		logger.Log().WithField("domain", domainNamesOf(row)).Info("Removing invalid Let's Encrypt cert assignment")
		db.Model(&row).Update("certificate_id", nil)
	}
}

// Register wires up API routes and performs automatic migrations.
func Register(ctx context.Context, router *gin.Engine, db *gorm.DB, cfg config.Config) (Registered, error) {
	// Caddy Manager - created early so it can be used by settings handlers for config reload
	caddyClient := caddy.NewClient(cfg.CaddyAdminAPI)
	caddyManager := caddy.NewManager(caddyClient, db, cfg.CaddyConfigDir, cfg.FrontendDir, cfg.ACMEStaging, cfg.Security)

	// Cerberus middleware applies the optional security suite checks (WAF, ACL, CrowdSec)
	cerb := cerberus.New(cfg.Security, db)

	return RegisterWithDeps(ctx, router, db, cfg, caddyManager, cerb, nil, nil)
}

// UptimeShutdownFunc blocks until the uptime execution pipeline (scheduler →
// worker pool → ingester) has drained and done its final flush after the app
// context is cancelled, or the passed grace context expires (spec §3.1.4 / S4).
// It is a no-op when the pipeline was never started.
type UptimeShutdownFunc func(graceCtx context.Context) error

// runWhenIdle runs fn once the database maintenance gate no longer defers
// background work, and not at all if ctx ends first. A nil gate is idle.
func runWhenIdle(ctx context.Context, gate *dbmaint.Gate, fn func(context.Context)) {
	if gate.WaitIdle(ctx) {
		fn(ctx)
	}
}

// uptimeStarters are the entry points of the six goroutines of the uptime
// pipeline.
type uptimeStarters struct {
	Bootstrap, Ingester, Pool, Scheduler, SyncLoop, Pruner func(context.Context)
}

// goTracked runs fn in a goroutine counted by wg, so WaitBackground can wait for it to return.
func goTracked(wg *sync.WaitGroup, fn func()) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		fn()
	}()
}

// startUptimePipeline starts the six uptime goroutines. Each waits for the
// database maintenance gate first, so a pending optimization never competes
// with monitoring for the pool's only connection; the wait ends on ctx, so the
// returned channel (closed when the ingester returns or never ran) still closes
// at shutdown. Every goroutine is counted by background.
func startUptimePipeline(ctx context.Context, gate *dbmaint.Gate, background *sync.WaitGroup, s uptimeStarters) (ingesterDone <-chan struct{}) {
	done := make(chan struct{})
	goTracked(background, func() {
		runWhenIdle(ctx, gate, s.Ingester)
		close(done)
	})
	goTracked(background, func() { runWhenIdle(ctx, gate, s.Bootstrap) })
	goTracked(background, func() { runWhenIdle(ctx, gate, s.Pool) })
	goTracked(background, func() { runWhenIdle(ctx, gate, s.Scheduler) })
	goTracked(background, func() { runWhenIdle(ctx, gate, s.SyncLoop) })
	goTracked(background, func() { runWhenIdle(ctx, gate, s.Pruner) })
	return done
}

// Registered is what RegisterWithDeps hands back to the caller: the uptime shutdown hook, and the CrowdSec
// lifecycle that the Tier 2 emergency server must share with the API handlers.
type Registered struct {
	UptimeShutdown UptimeShutdownFunc
	CrowdSec       handlers.CrowdsecLifecycle
	// BrowserOrigin is the cross-origin guard shared by the protected, session and import routes and the WebSocket
	// handlers. The settings API refreshes it when the public address changes.
	BrowserOrigin *middleware.BrowserOriginGuard

	// background counts the goroutines RegisterWithDeps started; uptime is the service whose checks they may spawn.
	// Both are nil when registration failed before anything started.
	background *sync.WaitGroup
	uptime     *services.UptimeService
}

// WaitBackground waits for the goroutines RegisterWithDeps started (uptime pipeline, stats, certificate expiry and
// the initial Caddy sync) and for the uptime service's own checks to return. Cancel the context passed to
// RegisterWithDeps first: the goroutines return only once it ends, and the wait gives up when waitCtx does.
// Close the database only after this returns, so no background query can reach a closed connection.
func (r Registered) WaitBackground(waitCtx context.Context) error {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r.background != nil {
			r.background.Wait()
		}
		if r.uptime != nil {
			r.uptime.Close()
		}
	}()
	select {
	case <-done:
		return nil
	case <-waitCtx.Done():
		return fmt.Errorf("background work did not stop: %w", waitCtx.Err())
	}
}

// RegisterWithDeps wires up API routes and performs automatic migrations with
// prebuilt dependencies. It returns the Registered handles; the caller invokes Registered.UptimeShutdown
// (after cancelling ctx) to wait out the ordered uptime teardown.
//
// gate is the database maintenance gate (GH #1422); nil behaves as a gate that
// is permanently idle. The caller installs gate.Middleware itself so it runs
// before every middleware registered here.
//
// pluginLoader is the DNS provider plugin loader shared with the caller's start-up load. nil builds one from cfg,
// so the signature list always comes from the configuration.
func RegisterWithDeps(ctx context.Context, router *gin.Engine, db *gorm.DB, cfg config.Config, caddyManager *caddy.Manager, cerb *cerberus.Cerberus, gate *dbmaint.Gate, pluginLoader *services.PluginLoaderService) (Registered, error) {
	services.SetEmergencyListener(cfg.Emergency)
	uptimeShutdown := UptimeShutdownFunc(func(context.Context) error { return nil })
	background := &sync.WaitGroup{}
	// Emergency bypass must be registered FIRST.
	// When a valid X-Emergency-Token is present from an authorized source,
	// it sets an emergency context flag and strips the token header so downstream
	// middleware (Cerberus/ACL/WAF/etc.) can honor the bypass without logging it.
	router.Use(middleware.EmergencyBypass(cfg.Security.ManagementCIDRs, db))

	// Enable gzip compression for API responses (reduces payload size ~70%)
	router.Use(compressionMiddleware())

	// Apply security headers middleware globally
	// This sets CSP, HSTS, X-Frame-Options, etc.
	securityHeadersCfg := middleware.SecurityHeadersConfig{
		IsDevelopment: cfg.Environment == "development",
	}
	router.Use(middleware.SecurityHeaders(securityHeadersCfg))

	// Create or update the schema first (shared with the server boot and the migrate command).
	if err := MigrateSchema(db); err != nil {
		return Registered{UptimeShutdown: uptimeShutdown}, err
	}
	// Invite tokens stored before hashing move to the hashed column so their links keep working. A failure is logged;
	// those invites answer 404 until they are sent again.
	if hashed, err := services.HashLegacyInviteTokens(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to hash legacy invite tokens; affected invites must be sent again")
	} else if hashed > 0 {
		logger.Log().WithField("count", hashed).Info("Hashed legacy invite tokens")
	}
	// Plaintext API keys from the previous release are discarded, never accepted, so nothing depends on them. A failure is
	// logged and retried on the next start.
	if cleared, err := services.DiscardLegacyAPIKeys(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to discard legacy API keys; retrying on next start")
	} else if cleared > 0 {
		logger.Log().WithField("count", cleared).Info("Discarded legacy plaintext API keys")
	}
	// Sign-in gateway flags that earlier builds stored without enforcing them are turned off once, before the first Caddy
	// apply (#1395). A failure is logged and retried on the next start.
	if _, err := services.ResetLegacyForwardAuthFlags(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to reset legacy sign-in gateway flags; retrying on next start")
	}
	// One-time clean-up of the message text that earlier builds stored with proxy apply results. A failure is logged and
	// retried on the next start.
	if err := clearApplyErrorText(context.Background(), db); err != nil {
		logger.Log().WithError(err).Warn("Failed to clear stored proxy apply messages; retrying on next start")
	}
	// main.go runs the same carry-over fatally before the reconciliation. This second pass is cleanup of anything an
	// older build wrote since, so a failure here is logged and the mode row is retried on the next start.
	if _, err := models.RetireCrowdSecModeSetting(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to retire CrowdSec mode setting — continuing startup")
	}

	// Decide synchronously, before the backup scheduler and every pipeline
	// goroutine exist, whether a database optimization is likely. Planning can
	// never block or fail startup (SafePlan); an unaffected install pays
	// milliseconds and the gate stays idle.
	startDatabaseMaintenance(ctx, gate, db, cfg)

	migrateViewerToPassthrough(db)

	// Rename or remove legacy-named SecurityConfig rows before seeding, so the seed finds the row readers use (#1727).
	if err := models.RepairDefaultSecurityConfigName(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to repair default SecurityConfig name — continuing startup")
	}

	// Seed the default SecurityConfig row on every startup (idempotent).
	// Missing on fresh installs causes GetStatus to return all-disabled zero values.
	if _, err := models.SeedDefaultSecurityConfig(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to seed default SecurityConfig — continuing startup")
	}

	// Choose the access lists that protect Charon's own interface, once, from the previous settings (an upgrade keeps
	// today's effective result). A failure is retried on the next start.
	if err := services.SeedManagementListsOnce(db, services.ACLEnabled(services.SettingGetter(db), cfg.Security)); err != nil {
		logger.Log().WithError(err).Warn("Failed to choose the management access lists — continuing startup, retried on the next start")
	}

	// Before the first proxy apply: a WAF that is on with no stored mode gets monitor (detection) mode, so it does not
	// block until an admin sets blocking (idempotent).
	if _, err := models.ReconcileWAFDetectionMode(db); err != nil {
		logger.Log().WithError(err).Warn("Failed to reconcile WAF detection mode — continuing startup")
	}

	warnUnrecognisedCerberusSwitches(db)

	// Let's Encrypt certs are auto-managed by Caddy and should not be assigned via certificate_id
	logger.Log().Info("Cleaning up invalid Let's Encrypt certificate associations...")
	cleanInvalidLetsEncryptCertAssignments(db, "proxy_hosts", func(h models.ProxyHost) string { return h.DomainNames })
	cleanInvalidLetsEncryptCertAssignments(db, "redirection_hosts", func(h models.RedirectionHost) string { return h.DomainNames })

	// Stored redirect targets that validation now refuses keep working as literals; this warns once per such row.
	services.WarnRefusedRedirectTargets(db)
	// Stored domain names that validation now refuses (for example a scheme or path) are left as they are; this warns once per entry.
	services.WarnInvalidStoredDomainNames(db)

	if caddyManager == nil {
		caddyClient := caddy.NewClient(cfg.CaddyAdminAPI)
		caddyManager = caddy.NewManager(caddyClient, db, cfg.CaddyConfigDir, cfg.FrontendDir, cfg.ACMEStaging, cfg.Security)
	}
	// Stored hosts whose forward target reaches an agent listener are left out of every apply.
	caddyManager.SetForwardTargetGuard(services.NewListenerTargetGuard(db))

	// One key service is built from the loaded key set and shared by every store
	// that holds secrets. secrets stays a nil interface when no usable current key
	// is configured: a typed nil would look configured to the consumers.
	// cfg.EncryptionKey is the alias of EncryptionKeys.Current; a config built
	// without the structured key set (tests, embedded callers) still gets its key.
	encryptionKeys := cfg.EncryptionKeys
	if encryptionKeys.Current == "" {
		encryptionKeys.Current = cfg.EncryptionKey
	}
	rotation, rotationErr := crypto.NewRotationService(db, encryptionKeys)
	var secrets crypto.VersionedCipher
	if rotationErr != nil {
		logRotationServiceFailure(rotationErr, cfg.EncryptionKey != "")
	} else {
		secrets = rotation
		if _, err := rotation.Reconcile(ctx); err != nil {
			logger.Log().WithError(err).Warn("Encryption key reconcile failed")
		}
	}
	caddyManager.SetSecretCipher(secrets)

	// Stored credentials are sealed at start-up once a key is configured. A failure is logged
	// and the values stay readable as entered until the next start.
	if err := sealStoredSecrets(ctx, db, secrets); err != nil {
		logger.Log().WithError(err).Warn("Failed to encrypt stored notification and mail credentials; retrying on next start")
	}
	// The console enrollment key is used once, to enroll, so a copy kept by an earlier release is cleared.
	if err := clearConsoleEnrollmentKeys(ctx, db); err != nil {
		logger.Log().WithError(err).Warn("Failed to clear stored console enrollment keys; retrying on next start")
	}

	// One mail service carries the stored SMTP password cipher; the notification service and
	// the settings and user handlers share it.
	mailService := services.NewMailService(db, services.WithMailSecretCipher(secrets))

	if cerb == nil {
		cerb = cerberus.New(cfg.Security, db)
	}

	router.GET("/api/v1/health", cerb.RateLimitMiddleware(), handlers.HealthHandler)
	// gin does not route HEAD to a GET route, so HEAD is registered explicitly:
	// it must answer like GET whether or not the maintenance gate is installed.
	router.HEAD("/api/v1/health", cerb.RateLimitMiddleware(), handlers.HealthHandler)

	// Metrics endpoint (Prometheus)
	reg := prometheus.NewRegistry()
	metrics.Register(reg)
	router.GET("/metrics", func(c *gin.Context) {
		promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).ServeHTTP(c.Writer, c.Request)
	})

	// The CrowdSec handler is the one owner of the engine state. It is built before the emergency, settings and
	// security handlers, which all receive this instance.
	crowdsecDataDir := cfg.Security.CrowdSecConfigDir
	// Use full path to CrowdSec binary to ensure it's found regardless of PATH
	crowdsecBinPath := os.Getenv("CHARON_CROWDSEC_BIN")
	if crowdsecBinPath == "" {
		crowdsecBinPath = "/usr/local/bin/crowdsec" // Default location in Alpine container
	}
	crowdsecHandler := newCrowdsecHandler(db, handlers.NewDefaultCrowdsecExecutor(), crowdsecBinPath, crowdsecDataDir, caddyManager).WithAppContext(ctx).WithCerberusCache(cerb)

	securityService := services.NewSecurityService(db)
	goTracked(background, func() {
		<-ctx.Done()
		securityService.Close()
	})

	// Emergency endpoint. The main listener has its own reset throttle so a flood here cannot
	// use up the loopback Tier 2 recovery budget.
	emergencyHandler := handlers.NewEmergencyHandlerWithDeps(db, caddyManager, cerb).
		WithManagementCIDRs(cfg.Security.ManagementCIDRs).
		WithCrowdsecLifecycle(crowdsecHandler)
	emergencyResetThrottle := middleware.NewEmergencyResetThrottle("main", securityService)
	emergency := router.Group("/api/v1/emergency")
	// Emergency endpoints must stay responsive; the reset route is throttled by its own middleware.
	emergency.POST("/security-reset", emergencyResetThrottle.Middleware(), emergencyHandler.SecurityReset)

	// Emergency token management (admin-only, protected by EmergencyBypass middleware)
	emergencyTokenService := services.NewEmergencyTokenService(db)
	emergencyTokenHandler := handlers.NewEmergencyTokenHandler(emergencyTokenService)
	emergency.POST("/token/generate", emergencyTokenHandler.GenerateToken)
	emergency.GET("/token/status", emergencyTokenHandler.GetTokenStatus)
	emergency.DELETE("/token", emergencyTokenHandler.RevokeToken)
	emergency.PATCH("/token/expiration", emergencyTokenHandler.UpdateTokenExpiration)

	// Auth routes
	authService := services.NewAuthService(db, cfg)
	authHandler := handlers.NewAuthHandlerWithDB(authService, db, cfg.Security.TrustedProxies)
	// Always-on per-client sign-in throttle (issue #1317). It runs after the Cerberus ACL (an ACL deny consumes no
	// budget) and before the credential checks, so unauthenticated floods are counted per client. auth.Use must run
	// before auth.Group: Gin copies the parent's handler chain into a child group.
	authRateLimiter, throttleErr := middleware.NewAuthRateLimiter(cfg.Security.AuthRateLimit, cfg.Security.TrustedProxies)
	if throttleErr != nil {
		return Registered{UptimeShutdown: uptimeShutdown}, fmt.Errorf("create sign-in throttle: %w", throttleErr)
	}
	// The resolver is the one place a request's credential is decided: a session token or an API key. Every
	// credential-checking middleware below shares it, so the rules cannot drift between routes.
	credentials := middleware.NewCredentialResolver(authService, services.NewAPIKeyService(db, time.Now), authRateLimiter)
	authMiddleware := credentials.Middleware()

	api := router.Group("/api/v1")
	api.Use(credentials.Optional())
	// Rate Limiting (Emergency/Go-layer) runs after optional auth so authenticated
	// admin control-plane requests can be exempted safely.
	api.Use(cerb.RateLimitMiddleware(apiBudgetExemptRoutes...))
	// Cerberus middleware (ACL, WAF Stats, CrowdSec Tracking) runs after Auth
	// because ACLs need to know if user is authenticated admin to apply whitelist bypass
	api.Use(cerb.Middleware())

	// Backup routes
	backupService := services.NewBackupService(&cfg, db, secrets)
	backupService.SetCaddyReloader(caddyManager) // spec §3.5 R1 post-restore reload
	if rotationErr == nil {
		// After a live restore the key registry is replaced; the rehydrator re-registers keys before Caddy reloads.
		backupService.SetEncryptionRehydrator(rotation)
	}
	backupRemoteService := services.NewBackupRemoteService(db, secrets, backupService.BackupDir)
	// Targets saved over http:// (WebDAV) or with TLS off (S3) before the encryption rules are flagged at start-up so they
	// keep working (D-36-17). A failure only means the flag is missing until the next start or live restore; uploads still work.
	if _, err := backupRemoteService.MarkExistingUnencryptedTargets(ctx); err != nil {
		logger.Log().WithError(err).Warn("Could not mark existing backup targets that send without encryption")
	}
	backupService.SetRemoteTargetRehydrator(backupRemoteService)                                                // re-applies the same backfill after a live restore
	backupService.AddRestoreFixup("caddy_apply_error_text", clearApplyErrorText)                                // a backup taken before the clean-up has its text cleared on restore
	backupService.AddRestoreFixup("forward_scheme_tls_upstreams", services.ForwardSchemeRestoreFixup)           // a backup taken before the reset holds https schemes that it resets
	backupService.AddRestoreFixup("plex_empty_header_strip", services.PlexHeaderRestoreFixup)                   // a backup taken before the cleanup holds placeholder X-Plex-* headers that it strips
	backupService.AddRestoreFixup("notification_provider_states", services.ReconcileNotificationProviderStates) // a restored backup keeps providers enabled as its start-up check would
	backupService.AddRestoreFixup("forward_auth_legacy_reset", services.ForwardAuthLegacyResetFixup)            // a backup taken before the reset holds gateway flags that it turns off (#1395)
	backupService.AddRestoreFixup("legacy_api_keys", services.DiscardLegacyAPIKeysFixup)                        // a backup taken before the discard holds plaintext keys that it clears again
	for _, fixup := range credentialRestoreFixups(secrets) {
		backupService.AddRestoreFixup(fixup.name, fixup.run)
	}
	backupService.SetRemoteUploadHook(backupRemoteService.TriggerUpload) // spec §3.7
	if gate != nil {
		// Scheduled backups wait (not dropped) while an optimization is pending.
		// Set before Start() so no cron tick can miss it.
		backupService.SetMaintenanceDeferrer(ctx, gate)
	}
	backupService.Start()                             // Start cron scheduler for scheduled backups
	backupService.SetSecurityService(securityService) // Async Backup/Restore Jobs §3.3.1: security-audit logging from inside the job goroutine
	backupHandler := handlers.NewBackupHandlerWithDeps(backupService, securityService, db)
	backupRemoteHandler := handlers.NewBackupRemoteHandler(backupRemoteService)

	// DB Health endpoint (uses backup service for last backup time). dbPath
	// is threaded through so Check runs its integrity scan on a dedicated
	// connection, not the shared db pool (spec §2.5d/§3.9).
	dbHealthHandler := handlers.NewDBHealthHandler(db, backupService, cfg.DatabasePath)
	router.GET("/api/v1/health/db", dbHealthHandler.Check)

	// Log routes
	logService := services.NewLogService(&cfg)
	logsHandler := handlers.NewLogsHandler(logService)

	// WebSocket tracker for connection monitoring
	wsTracker := services.NewWebSocketTracker()
	wsStatusHandler := handlers.NewWebSocketStatusHandler(wsTracker)

	// Notification Service (needed for multiple handlers)
	notificationService := services.NewNotificationService(db, mailService, services.WithSecretCipher(secrets), services.WithLifetime(ctx))
	// Security event notices for refused requests go through the same delivery path as other notifications.
	securityEventNotifier := services.NewSecurityEventNotifier(notificationService, notificationService.SecurityEventSubscriptions)
	cerb.SetSecurityEventNotifier(securityEventNotifier)

	// Ensure notify-only provider migration reconciliation at boot
	if err := notificationService.EnsureNotifyOnlyProviderMigration(context.Background()); err != nil {
		return Registered{UptimeShutdown: uptimeShutdown}, fmt.Errorf("notify-only provider migration: %w", err)
	}

	// Remote Server Service (needed for Docker handler)
	remoteServerService := services.NewRemoteServerService(db)

	// Security Notification Handler
	dataRoot := filepath.Dir(cfg.DatabasePath)
	securityNotificationHandler := handlers.NewSecurityNotificationHandler(notificationService)

	logAuthThrottlePolicy(authRateLimiter.Status())
	authHandler.SetPasswordAttemptGuard(authRateLimiter)
	authHandler.SetVerifyFailureCharger(authRateLimiter)

	// Cross-origin check for cookie sessions. It trusts the configured public address (read from the database here and
	// on every public address save, never per request), so a proxy that rewrites Host does not refuse its own page.
	apiTrustedProxies := security.NewTrustedProxyMatcher(cfg.Security.TrustedProxies)
	// One quota covers the four live streams: 8 per user, 64 in total.
	streamQuota := services.NewStreamQuota(services.MaxStreamsPerUser, services.MaxStreamsTotal)
	browserOrigin := middleware.NewBrowserOriginGuard(func() (string, bool) {
		return utils.GetConfiguredPublicURL(db)
	})
	// A live backup restore swaps in the restored public address, so the guard is refreshed after it.
	backupService.SetBrowserOriginRefresher(browserOrigin)

	auth := api.Group("/auth")
	auth.Use(authRateLimiter.Middleware())
	auth.POST("/login", authHandler.Login)
	// Forward auth endpoint for Caddy (public, validates session internally)
	auth.GET("/verify", authHandler.Verify)
	auth.GET("/status", authHandler.VerifyStatus)

	// Self-service session routes — accessible to all authenticated users including passthrough
	authSession := auth.Group("", authMiddleware)
	authSession.Use(middleware.EnforceCredentialPolicy())
	authSession.Use(middleware.RequireSameOriginForBrowserAuth(browserOrigin))
	authSession.POST("/logout", authHandler.Logout)
	authSession.POST("/refresh", authHandler.Refresh)
	authSession.GET("/me", authHandler.Me)
	authSession.POST("/change-password", authHandler.ChangePassword)
	authSession.GET("/accessible-hosts", authHandler.GetAccessibleHosts)
	authSession.GET("/check-host/:uuid", authHandler.CheckHostAccess)
	authSession.POST("/forward-auth/session", authHandler.ForwardAuthSession)
	hostIconHandler := handlers.NewHostIconHandler(db, services.NewHostIconService(db), hosticon.NewLibrary())
	authSession.GET("/host-icons/:uuid", hostIconHandler.Serve)

	// User handler (public endpoints)
	userHandler := handlers.NewUserHandler(db, authService)
	userHandler.SetPasswordAttemptGuard(authRateLimiter)
	setupCodeGuard, setupIssue, err := services.IssueStartupSetupCode(db, cfg.SetupToken)
	if err != nil {
		return Registered{}, fmt.Errorf("first-run setup code: %w", err)
	}
	logStartupSetupCode(setupIssue)
	userHandler.SetSetupCodeGuard(setupCodeGuard)
	api.GET("/setup", userHandler.GetSetupStatus)
	api.POST("/setup", userHandler.Setup)
	api.GET("/invite/validate", authRateLimiter.Limit(middleware.AuthRateLimitSession), userHandler.ValidateInvite)
	api.POST("/invite/accept", handlers.LimitSmallJSONBody(), userHandler.AcceptInvite)

	// Dropbox/Google Drive OAuth2 callback (spec §3.3/§3.8, Issue #32 Phase 2
	// Commit 3). Deliberately registered here, OUTSIDE both `protected` (auth
	// middleware) and `management` (RequireManagementAccess) — the browser
	// arrives at this URL directly from Dropbox/Google after the user
	// approves access, with no Charon session/cookie/JWT of any kind. A
	// session check here cannot succeed and is not the real control: this
	// route's entire security rests on the single-use, time-bound `state`
	// CSRF token issued by OAuthStart and consumed inside OAuthCallback
	// (BackupRemoteService.ConsumeOAuthState) — an unrecognized, reused, or
	// expired state is rejected outright before any target is looked up or
	// mutated. Do not add auth middleware to this route.
	api.GET("/backups/remote-targets/oauth/:provider/callback", backupRemoteHandler.OAuthCallback)

	// Uptime Service - define early so it can be used during route registration.
	// NewUptimeService also constructs uptimeService.Ingester (the buffered
	// heartbeat write path, spec §3.3) so later commits can hold a stable
	// reference for GET /api/v1/uptime/health. Its Run loop is not started here
	// — nothing sends to it until the scheduler commit — so it stays inert.
	uptimeService := services.NewUptimeService(db, notificationService)

	// Bounded worker pool + one shared keep-alive SSRF-safe HTTP client (spec
	// §3.2). Constructed here and hung on uptimeService so C7's
	// GET /api/v1/uptime/health can hold a stable reference. Its Run loop is NOT
	// started until the scheduler commit (C5), so it stays inert: QueueDepth()
	// and EnqueueDropped() return 0 and no goroutines are spawned. Constructed
	// after NewUptimeService (needs uptimeService.Ingester + uptimeCfg) and
	// before SetOrthrusResolver — the pool reads the resolver lazily per check.
	uptimeService.Pool = services.NewUptimeWorkerPool(uptimeService)

	protected := api.Group("/")
	protected.Use(authMiddleware)
	// Refuses API keys on session-only routes. It is registered before any subgroup, so every route under protected
	// is checked against the credential policy table.
	protected.Use(middleware.EnforceCredentialPolicy())
	// Every unsafe method on this group is checked for cross-origin browser requests. Requests with an Authorization
	// header and non-browser clients pass, and safe methods are not checked. Registered before any subgroup so that
	// management, managementAdmin and the security groups inherit it.
	protected.Use(middleware.RequireSameOriginForBrowserAuth(browserOrigin))
	{
		// Self-service routes — accessible to all authenticated users including passthrough
		protected.GET("/user/profile", userHandler.GetProfile)
		protected.POST("/user/profile", userHandler.UpdateProfile)
		protected.POST("/user/api-key", userHandler.RegenerateAPIKey)
		protected.DELETE("/user/api-key", userHandler.RevokeAPIKey)

		// Changelog / "What's New" — self-service, all authenticated
		// roles (RolePassthrough rejected in-handler via
		// rejectPassthrough, same as the profile routes above).
		changelogService := newChangelogService(version.Version, cfg.Environment, os.Getenv("CHARON_CHANGELOG_VERSION"))
		changelogHandler := handlers.NewChangelogHandler(db, changelogService)
		protected.GET("/changelog/status", changelogHandler.Status)
		protected.GET("/changelog/all", changelogHandler.All)
		protected.POST("/changelog/ack", changelogHandler.Ack)
		protected.POST("/changelog/opt-in", changelogHandler.OptIn)

		// Management routes — blocked for passthrough users
		management := protected.Group("/")
		management.Use(middleware.RequireManagementAccess())

		// managementAdmin — admin-only sibling of the management group, for
		// routes that mutate or expose privileged infrastructure. Mirrors the
		// securityAdmin / authenticatedAdmin idiom; the subgroup middleware is
		// the only guard (no redundant in-handler role checks). Reused by
		// subsequent management-API hardening work.
		managementAdmin := management.Group("/")
		managementAdmin.Use(middleware.RequireRole(models.RoleAdmin))

		// Backups. Static routes (settings, remote-targets, upload, jobs) are
		// registered alongside the pre-existing /:filename[...] wildcard
		// routes — see routes_backup_test.go for the required regression
		// test proving Gin's router resolves them to their intended
		// handlers rather than the :filename wildcard (spec §3.3). "jobs" is
		// the same pattern (Async Backup/Restore Jobs plan, §3.2.3): a
		// static first-segment sibling of :filename, and no real backup
		// filename is ever literally "jobs".
		management.GET("/backups", backupHandler.List)
		management.POST("/backups", backupHandler.Create) // 202 + {job_id,type,status}, spec §3.2.1
		management.GET("/backups/jobs/:job_id", backupHandler.GetJob)
		management.POST("/backups/upload", backupHandler.Upload)
		management.GET("/backups/settings", backupHandler.GetSettings)      // management-level
		management.PUT("/backups/settings", backupHandler.UpdateSettings)   // admin (checked in-handler)
		management.GET("/backups/remote-targets", backupRemoteHandler.List) // admin (checked in-handler)
		management.POST("/backups/remote-targets", backupRemoteHandler.Create)
		management.PUT("/backups/remote-targets/:uuid", backupRemoteHandler.Update)
		management.DELETE("/backups/remote-targets/:uuid", backupRemoteHandler.Delete)
		management.POST("/backups/remote-targets/:uuid/test", backupRemoteHandler.Test)
		management.POST("/backups/remote-targets/test-draft", backupRemoteHandler.TestDraft)                   // admin (checked in-handler); stateless SFTP host-key discovery for draft configs
		management.POST("/backups/remote-targets/:uuid/oauth/start", backupRemoteHandler.OAuthStart)           // admin (checked in-handler)
		management.POST("/backups/remote-targets/:uuid/oauth/disconnect", backupRemoteHandler.OAuthDisconnect) // admin (checked in-handler)
		management.DELETE("/backups/:filename", backupHandler.Delete)
		management.GET("/backups/:filename/download", backupHandler.Download)
		management.POST("/backups/:filename/restore", backupHandler.Restore) // 202 + {job_id,type,status}, spec §3.2.2
		management.POST("/backups/:filename/validate", backupHandler.Validate)

		// Logs
		// WebSocket endpoints
		logsWSHandler := handlers.NewLogsWSHandler(wsTracker).WithOriginPolicy(browserOrigin, apiTrustedProxies).WithStreamQuota(streamQuota)
		management.GET("/logs/live", logsWSHandler.HandleWebSocket)
		management.GET("/logs", logsHandler.List)
		management.GET("/logs/:filename", logsHandler.Read)
		management.GET("/logs/:filename/download", logsHandler.Download)

		// WebSocket status monitoring
		management.GET("/websocket/connections", wsStatusHandler.GetConnections)
		management.GET("/websocket/stats", wsStatusHandler.GetStats)

		// Security Notification Settings - Use handler created earlier for event intake
		management.GET("/security/notifications/settings", securityNotificationHandler.DeprecatedGetSettings)
		management.PUT("/security/notifications/settings", securityNotificationHandler.DeprecatedUpdateSettings)
		management.GET("/notifications/settings/security", securityNotificationHandler.GetSettings)
		management.PUT("/notifications/settings/security", securityNotificationHandler.UpdateSettings)

		// System permissions diagnostics and repair
		systemPermissionsHandler := handlers.NewSystemPermissionsHandler(cfg, securityService, nil)
		management.GET("/system/permissions", systemPermissionsHandler.GetPermissions)
		management.POST("/system/permissions/repair", middleware.RequireRole(models.RoleAdmin), systemPermissionsHandler.RepairPermissions)

		// Database maintenance card and the "reclaim space on next restart"
		// request (GH #1422). Admin-only: it exposes sizes and sets a flag.
		if sqlDB, sqlErr := db.DB(); sqlErr != nil {
			logger.Log().WithError(sqlErr).Warn("Database maintenance API disabled: could not access the SQL handle")
		} else {
			dbMaintHandler := handlers.NewDatabaseMaintenanceHandler(sqlDB, cfg.DatabasePath, cfg.DBCompactOnStart)
			managementAdmin.GET("/system/database", dbMaintHandler.GetStatus)
			managementAdmin.POST("/system/database/optimize-on-restart", dbMaintHandler.RequestOptimize)
			managementAdmin.DELETE("/system/database/optimize-on-restart", dbMaintHandler.CancelOptimize)
		}

		// Audit Logs
		auditLogHandler := handlers.NewAuditLogHandler(securityService)
		// Audit records expose other users' emails, source IPs and
		// security-event detail — admin-only (info disclosure to a
		// lower-privilege role otherwise).
		managementAdmin.GET("/audit-logs", auditLogHandler.List)
		managementAdmin.GET("/audit-logs/:uuid", auditLogHandler.Get)

		// Settings - with CaddyManager and Cerberus for security settings reload
		settingsHandler := handlers.NewSettingsHandlerWithDeps(db, caddyManager, cerb, securityService, dataRoot).
			WithCrowdsecLifecycle(crowdsecHandler).WithBrowserOriginRefresher(browserOrigin).WithACLMode(cfg.Security.ACLMode)
		attachMailService(mailService, settingsHandler, userHandler)

		// Settings reads load for every role; every mutation is admin-only
		// (per-route guard here + belt-and-braces in-handler checks retained).
		management.GET("/settings", settingsHandler.GetSettings)
		management.POST("/settings", middleware.RequireRole(models.RoleAdmin), settingsHandler.UpdateSetting)
		management.PATCH("/settings", middleware.RequireRole(models.RoleAdmin), settingsHandler.UpdateSetting) // E2E tests use PATCH
		management.PATCH("/config", middleware.RequireRole(models.RoleAdmin), settingsHandler.PatchConfig)     // Bulk configuration update

		// Logo upload/delete — admin only
		logoHandler := handlers.NewLogoHandler(db, dataRoot)
		management.POST("/settings/logo", middleware.RequireRole(models.RoleAdmin), logoHandler.UploadLogo)
		management.DELETE("/settings/logo", middleware.RequireRole(models.RoleAdmin), logoHandler.DeleteLogo)

		// Banner upload/delete — admin only (enforced inside ImageUploadHandler)
		bannerHandler := handlers.NewBannerHandler(db, dataRoot)
		management.POST("/settings/banner", middleware.RequireRole(models.RoleAdmin), bannerHandler.UploadBanner)
		management.DELETE("/settings/banner", middleware.RequireRole(models.RoleAdmin), bannerHandler.DeleteBanner)

		// User-created named themes — available to all management users (not admin-only)
		themeHandler := handlers.NewCustomThemeHandler(db)
		management.GET("/themes", themeHandler.ListThemes)
		management.POST("/themes", themeHandler.CreateTheme)
		management.PUT("/themes/:id", themeHandler.UpdateTheme)
		management.DELETE("/themes/:id", themeHandler.DeleteTheme)

		// SMTP Configuration
		management.GET("/settings/smtp", middleware.RequireRole(models.RoleAdmin), settingsHandler.GetSMTPConfig)
		management.POST("/settings/smtp", middleware.RequireRole(models.RoleAdmin), settingsHandler.UpdateSMTPConfig)
		management.POST("/settings/smtp/test", middleware.RequireRole(models.RoleAdmin), settingsHandler.TestSMTPConfig)
		management.POST("/settings/smtp/test-email", middleware.RequireRole(models.RoleAdmin), settingsHandler.SendTestEmail)

		// URL Validation
		management.POST("/settings/validate-url", middleware.RequireRole(models.RoleAdmin), handlers.LimitSmallJSONBody(), settingsHandler.ValidatePublicURL)
		management.POST("/settings/test-url", middleware.RequireRole(models.RoleAdmin), handlers.LimitSmallJSONBody(), settingsHandler.TestPublicURL)

		// Feature flags (DB-backed with env fallback)
		featureFlagsHandler := handlers.NewFeatureFlagsHandler(db, caddyManager, cerb)
		management.GET("/feature-flags", featureFlagsHandler.GetFlags)
		management.PUT("/feature-flags", middleware.RequireRole(models.RoleAdmin), featureFlagsHandler.UpdateFlags)

		// User Management (admin only routes are in RegisterRoutes)
		management.GET("/users", userHandler.ListUsers)
		management.POST("/users", userHandler.CreateUser)
		management.POST("/users/invite", userHandler.InviteUser)
		management.POST("/users/preview-invite-url", userHandler.PreviewInviteURL)
		management.GET("/users/:id", userHandler.GetUser)
		management.PUT("/users/:id", userHandler.UpdateUser)
		management.DELETE("/users/:id", userHandler.DeleteUser)
		management.PUT("/users/:id/permissions", userHandler.UpdateUserPermissions)
		management.POST("/users/:id/resend-invite", userHandler.ResendInvite)

		// Updates
		updateService := services.NewUpdateService()
		updateHandler := handlers.NewUpdateHandler(updateService)
		management.GET("/system/updates", updateHandler.Check)

		// System info
		systemHandler := handlers.NewSystemHandler()
		management.GET("/system/my-ip", systemHandler.GetMyIP)

		// Notifications
		notificationHandler := handlers.NewNotificationHandler(notificationService)
		management.GET("/notifications", notificationHandler.List)
		management.POST("/notifications/:id/read", notificationHandler.MarkAsRead)
		management.POST("/notifications/read-all", notificationHandler.MarkAllAsRead)

		// Domains
		domainHandler := handlers.NewDomainHandler(db, notificationService)
		management.GET("/domains", domainHandler.List)
		management.POST("/domains", middleware.RequireRole(models.RoleAdmin), domainHandler.Create)
		management.DELETE("/domains/:id", middleware.RequireRole(models.RoleAdmin), domainHandler.Delete)

		// DNS Providers - only available if encryption key is configured
		var orthrusServer *orthrus.OrthrusServer
		if secrets != nil {
			dnsProviderService := services.NewDNSProviderService(db, secrets)
			dnsProviderHandler := handlers.NewDNSProviderHandler(dnsProviderService)
			// DNS provider reads back the role=user-reachable DNSProviders
			// page; every mutation and the credential-test endpoints
			// (DNS API credentials + ACME control) are admin-only.
			adminRole := middleware.RequireRole(models.RoleAdmin)
			management.GET("/dns-providers", dnsProviderHandler.List)
			management.POST("/dns-providers", adminRole, dnsProviderHandler.Create)
			management.GET("/dns-providers/types", dnsProviderHandler.GetTypes)
			management.GET("/dns-providers/:id", dnsProviderHandler.Get)
			management.PUT("/dns-providers/:id", adminRole, dnsProviderHandler.Update)
			management.DELETE("/dns-providers/:id", adminRole, dnsProviderHandler.Delete)
			management.POST("/dns-providers/:id/test", adminRole, dnsProviderHandler.Test)
			management.POST("/dns-providers/test", adminRole, dnsProviderHandler.TestCredentials)
			// Audit logs for DNS providers — actor PII, admin-only.
			managementAdmin.GET("/dns-providers/:id/audit-logs", auditLogHandler.ListByProvider)

			// DNS Provider Auto-Detection (Phase 4)
			dnsDetectionService := services.NewDNSDetectionService(db)
			dnsDetectionHandler := handlers.NewDNSDetectionHandler(dnsDetectionService)
			management.POST("/dns-providers/detect", adminRole, dnsDetectionHandler.Detect)
			management.GET("/dns-providers/detection-patterns", dnsDetectionHandler.GetPatterns)

			// Multi-Credential Management (Phase 3)
			credentialService := services.NewCredentialService(db, secrets)
			credentialHandler := handlers.NewCredentialHandler(credentialService, dnsProviderService)
			management.GET("/dns-providers/:id/credentials", credentialHandler.List)
			management.POST("/dns-providers/:id/credentials", adminRole, credentialHandler.Create)
			management.GET("/dns-providers/:id/credentials/:cred_id", credentialHandler.Get)
			management.PUT("/dns-providers/:id/credentials/:cred_id", adminRole, credentialHandler.Update)
			management.DELETE("/dns-providers/:id/credentials/:cred_id", adminRole, credentialHandler.Delete)
			management.POST("/dns-providers/:id/credentials/:cred_id/test", adminRole, credentialHandler.Test)
			management.POST("/dns-providers/:id/enable-multi-credentials", adminRole, credentialHandler.EnableMultiCredentials)

			// Encryption Management - Admin only endpoints
			// Derive from managementAdmin for defense-in-depth: the
			// handlers already call isAdmin(c), but the subgroup guard
			// removes the "silent 200 if that check is ever dropped" risk.
			encryptionHandler := handlers.NewEncryptionHandler(rotation, securityService)
			adminEncryption := managementAdmin.Group("/admin/encryption")
			adminEncryption.GET("/status", encryptionHandler.GetStatus)
			adminEncryption.POST("/rotate", encryptionHandler.Rotate)
			adminEncryption.GET("/history", encryptionHandler.GetHistory)
			adminEncryption.POST("/validate", encryptionHandler.Validate)

			// Plugin Management (Phase 5) - Admin only endpoints
			if pluginLoader == nil {
				pluginLoader = services.NewPluginLoaderService(db, cfg.PluginsDir, cfg.PluginCacheDir, cfg.PluginSignatures)
			}
			pluginHandler := handlers.NewPluginHandler(db, pluginLoader)
			adminPlugins := management.Group("/admin/plugins")
			adminPlugins.GET("", pluginHandler.ListPlugins)
			adminPlugins.GET("/:id", pluginHandler.GetPlugin)
			// Mutations are admin-only (deny-by-default). Listing stays on
			// management so the role=user-reachable /dns/plugins page loads.
			adminPlugins.POST("/:id/enable", middleware.RequireRole(models.RoleAdmin), pluginHandler.EnablePlugin)
			adminPlugins.POST("/:id/disable", middleware.RequireRole(models.RoleAdmin), pluginHandler.DisablePlugin)
			adminPlugins.POST("/reload", middleware.RequireRole(models.RoleAdmin), pluginHandler.ReloadPlugins)

			// Manual DNS Challenges (Phase 1) - For users without automated DNS API access
			manualChallengeService := services.NewManualChallengeService(db)
			manualChallengeHandler := handlers.NewManualChallengeHandler(manualChallengeService, dnsProviderService)
			// All manual-challenge routes are provider-mutation-adjacent
			// (ACME control) with no role=user read need — admin-only.
			manualChallengeHandler.RegisterRoutes(managementAdmin)

			// Hecate Tunnel & Pathway Manager
			tunnelMgr := hecate.NewTunnelManager(db, secrets)
			tunnelMgr.RegisterFactory(models.ProviderCloudflare, cfprovider.Factory)
			tunnelMgr.RegisterFactory(models.ProviderTailscale, tsprovider.Factory)
			tunnelMgr.RegisterFactory(models.ProviderZeroTier, ztprovider.Factory)
			tunnelMgr.RegisterFactory(models.ProviderNetBird, nbprovider.Factory)
			if startErr := tunnelMgr.Start(ctx); startErr != nil {
				logger.Log().WithError(startErr).Warn("Hecate TunnelManager failed to start")
			}

			orthrusCA, caErr := orthrus.NewInternalCA(dataRoot)
			if caErr == nil {
				var serverErr error
				orthrusServer, serverErr = orthrus.NewOrthrusServer(db, orthrusCA)
				if serverErr != nil {
					logger.Log().WithError(serverErr).Warn("Orthrus server initialization failed — agent tunnel feature unavailable")
				}
			} else {
				logger.Log().WithError(caErr).Warn("Orthrus CA initialization failed — agent tunnel feature unavailable")
			}

			hecateSvc := services.NewHecateService(db, secrets, tunnelMgr)
			orthrsuSvc := services.NewOrthrusService(db, orthrusServer)

			hecateHandler := handlers.NewHecateHandler(hecateSvc)
			hecateHandler.RegisterRoutes(management, managementAdmin)

			orthrusHandler := handlers.NewOrthrusHandler(orthrsuSvc, securityService)
			orthrusHandler.RegisterRoutes(management, managementAdmin)
			orthrusHandler.SetConfigApplier(caddyManager)

			if orthrusServer != nil {
				orthrusHandler.SetProxyResolver(orthrusServer)
				// Wires write-path audit logging (Section 3.3.7 of the
				// Orthrus write-mode spec) — securityService satisfies
				// orthrus.AuditLogger structurally; orthrus never imports
				// services directly (see AuditLogger's doc comment in
				// muzzle.go for why that import direction is a cycle).
				orthrusServer.SetAuditLogger(securityService)
			}

			hecateWSHandler := handlers.NewHecateWSHandler(hecateSvc, wsTracker).WithOriginPolicy(browserOrigin, apiTrustedProxies).WithStreamQuota(streamQuota)
			management.GET("/ws/hecate/logs/:uuid", hecateWSHandler.StreamLogs)

			if orthrusServer != nil {
				api.GET("/ws/orthrus/connect", orthrusServer.HandleWebSocket)
				// The live agent ports take part in the forward target checks. A newly connected agent may own a port that a stored host already targets, so the config is re-applied in the background.
				services.SetOrthrusListenerSource(orthrusServer)
				orthrusServer.SetListenerStartedHook(backgroundReapply(caddyManager))
			}
		} else if cfg.EncryptionKey != "" {
			logger.Log().Warn("CHARON_ENCRYPTION_KEY is set but could not be loaded - DNS provider and plugin features will be unavailable")
		} else {
			logger.Log().Warn("CHARON_ENCRYPTION_KEY not set - DNS provider and plugin features will be unavailable")
		}

		// Docker - Always register routes even if Docker is unavailable
		// The service will return proper error messages when Docker is not accessible
		dockerService := services.NewDockerService()
		dockerHandler := handlers.NewDockerHandler(dockerService, remoteServerService)
		if orthrusServer != nil {
			dockerHandler.SetOrthrusResolver(orthrusServer)
			uptimeService.SetOrthrusResolver(orthrusServer)
		}
		dockerHandler.RegisterRoutes(management)

		// Uptime Service — reuse the single uptimeService instance (defined above)
		// to share in-memory state (mutexes, notification batching) between
		// background checker, ProxyHostHandler, and API handlers.
		uptimeHandler := handlers.NewUptimeHandler(uptimeService)
		// Monitor reads stay available to every management user. Monitor
		// changes (targets are probed from the server) are administrator-only.
		management.GET("/uptime/monitors", uptimeHandler.List)
		// Static /summary is registered alongside the /:id/history param route
		// on the same segment; gin resolves the literal first (N4 smoke test).
		management.GET("/uptime/monitors/summary", uptimeHandler.Summary)
		management.GET("/uptime/monitors/:id/history", uptimeHandler.GetHistory)
		managementAdmin.POST("/uptime/monitors", uptimeHandler.Create)
		managementAdmin.PUT("/uptime/monitors/:id", uptimeHandler.Update)
		managementAdmin.DELETE("/uptime/monitors/:id", uptimeHandler.Delete)
		managementAdmin.POST("/uptime/monitors/:id/check", uptimeHandler.CheckMonitor)
		managementAdmin.POST("/uptime/sync", uptimeHandler.Sync)
		// Pipeline back-pressure counters (ingester drops, pool enqueue drops,
		// queue depth, active worker count). Refs live on uptimeService.
		management.GET("/uptime/health", uptimeHandler.Health)

		// Notification Providers
		notificationProviderHandler := handlers.NewNotificationProviderHandlerWithDeps(notificationService, securityService, dataRoot)
		management.GET("/notifications/providers", notificationProviderHandler.List)
		management.POST("/notifications/providers", notificationProviderHandler.Create)
		management.PUT("/notifications/providers/:id", notificationProviderHandler.Update)
		management.DELETE("/notifications/providers/:id", notificationProviderHandler.Delete)
		// Test/Preview send test messages / render templates with provider
		// config and have no in-handler admin check — admin-only.
		management.POST("/notifications/providers/test", middleware.RequireRole(models.RoleAdmin), notificationProviderHandler.Test)
		management.POST("/notifications/providers/preview", middleware.RequireRole(models.RoleAdmin), notificationProviderHandler.Preview)
		management.GET("/notifications/templates", notificationProviderHandler.Templates)

		// Web Push provisioning + subscription lifecycle (PR #1340).
		// Provisioning creates the shared VAPID identity, so it is admin-only,
		// mirroring Test/Preview above; the VAPID public key read and the
		// subscribe/list/unsubscribe routes are self-service for any
		// authenticated management-access user (§3.4.0).
		webPushHandler := handlers.NewWebPushHandler(notificationService)
		management.POST("/notifications/providers/webpush/provision", middleware.RequireRole(models.RoleAdmin), webPushHandler.Provision)
		management.GET("/notifications/providers/webpush/vapid-public-key", webPushHandler.VAPIDPublicKey)
		management.POST("/notifications/providers/webpush/subscriptions", webPushHandler.Subscribe)
		management.GET("/notifications/providers/webpush/subscriptions", webPushHandler.ListSubscriptions)
		management.DELETE("/notifications/providers/webpush/subscriptions/:id", webPushHandler.Unsubscribe)

		// External notification templates (saved templates for providers)
		notificationTemplateHandler := handlers.NewNotificationTemplateHandlerWithDeps(notificationService, securityService, dataRoot)
		management.GET("/notifications/external-templates", notificationTemplateHandler.List)
		management.POST("/notifications/external-templates", notificationTemplateHandler.Create)
		management.PUT("/notifications/external-templates/:id", notificationTemplateHandler.Update)
		management.DELETE("/notifications/external-templates/:id", notificationTemplateHandler.Delete)
		management.POST("/notifications/external-templates/preview", middleware.RequireRole(models.RoleAdmin), notificationTemplateHandler.Preview)

		// Ensure uptime feature flag exists to avoid record-not-found logs
		defaultUptime := models.Setting{Key: "feature.uptime.enabled", Value: "true", Type: "bool", Category: "feature"}
		if err := db.Where(models.Setting{Key: defaultUptime.Key}).Attrs(defaultUptime).FirstOrCreate(&defaultUptime).Error; err != nil {
			logger.Log().WithError(err).Warn("Failed to ensure uptime feature flag default")
		}

		// Seed the uptime.* tuning defaults (spec §3.6.1). These feed the
		// hot-reloading uptimeConfig snapshot; bounds are enforced in
		// SettingsHandler.UpdateSetting.
		for _, s := range []models.Setting{
			{Key: "uptime.default_interval_seconds", Value: "60", Type: "int", Category: "uptime"},
			{Key: "uptime.worker_pool_size", Value: "30", Type: "int", Category: "uptime"},
			{Key: "uptime.heartbeat_retention_days", Value: "30", Type: "int", Category: "uptime"},
		} {
			seed := s
			if err := db.Where(models.Setting{Key: seed.Key}).Attrs(seed).FirstOrCreate(&seed).Error; err != nil {
				logger.Log().WithError(err).WithField("key", seed.Key).Warn("Failed to ensure uptime setting default")
			}
		}

		if err := services.MigrateUptimeRetentionDefault(db); err != nil {
			logger.Log().WithError(err).Warn("Failed to apply uptime retention default migration; will retry next boot")
		}

		// Runs before the first Caddy apply, so the first generated config already uses the reset schemes.
		if hosts, locations, err := services.MigrateForwardSchemes(db); err != nil {
			logger.Log().WithError(err).Error("Failed to set the upstream scheme of existing proxy hosts; will retry next boot")
		} else {
			services.ReportForwardSchemeMigration(hosts, locations)
		}

		if changed, err := services.MigratePlexEmptyHeaders(db); err != nil {
			logger.Log().WithError(err).Error("Failed to remove copied Plex placeholder headers from existing proxy hosts; will retry next boot")
		} else {
			services.ReportPlexHeaderMigration(changed)
		}

		if err := services.ExpireOwnerlessChallenges(db); err != nil {
			logger.Log().WithError(err).Warn("Failed to close manual DNS challenges without an owner; will retry next boot")
		}

		// Ensure security header presets exist
		secHeadersSvc := services.NewSecurityHeadersService(db)
		if err := secHeadersSvc.EnsurePresetsExist(); err != nil {
			logger.Log().WithError(err).Warn("Failed to initialize security header presets")
		}

		// --- Uptime execution pipeline (spec §3.1) -------------------------
		// The legacy 60s ticker go-func is gone. Checks are now driven by the
		// per-monitor scheduler; writes flow through the buffered ingester; the
		// bounded worker pool runs the probes. SyncMonitors moves to its own
		// 5-minute loop.
		uptimeScheduler := services.NewUptimeScheduler(uptimeService.Pool)
		uptimeSyncLoop := services.NewUptimeSyncLoop(uptimeService)
		uptimePruner := services.NewUptimePruner(uptimeService.Pool)
		if sqlDB, sqlErr := db.DB(); sqlErr != nil {
			logger.Log().WithError(sqlErr).Warn("Database space maintenance disabled: could not access the SQL handle")
		} else {
			uptimePruner.SetSpaceReclaimer(dbmaint.NewReclaimer(sqlDB, cfg.DatabasePath, cfg.DBCompactOnStart,
				dbmaint.NewAdvisor(dbmaint.StoreHistory(dbmaint.NewStore(sqlDB), cfg.DatabasePath))))
		}

		// Boot-time reconcile: CleanupStaleFailureCounts + one SyncMonitors,
		// after a short delay so Caddy/DB settle. No initial CheckAll.
		bootstrapUptime := func(ctx context.Context) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			enabled := true
			var s models.Setting
			if err := db.Where("key = ?", "feature.uptime.enabled").First(&s).Error; err == nil {
				enabled = s.Value == "true"
			}
			runInitialUptimeBootstrap(
				enabled,
				uptimeService,
				func(err error, msg string) { logger.Log().WithError(err).Warn(msg) },
				func(err error, msg string) { logger.Log().WithError(err).Error(msg) },
			)
		}

		// Ordered teardown chain (S4 / spec §3.1.4): on ctx cancel the
		// scheduler stops enqueuing first, the pool then drains its workers and
		// closes the ingester's results channel (it is the sole sender), and
		// the ingester does a final flush before Run returns. uptimeShutdown
		// blocks until that final flush completes (or a grace deadline).
		// The retention pruner (spec §3.4) is an independent goroutine: it aborts
		// on the same ctx between chunks and is safe to cut at any chunk boundary,
		// so it is deliberately NOT part of the ordered ingester-drain chain above.
		uptimeIngesterDone := startUptimePipeline(ctx, gate, background, uptimeStarters{
			Bootstrap: bootstrapUptime,
			Ingester:  uptimeService.Ingester.Run,
			Pool:      uptimeService.Pool.Run,
			Scheduler: uptimeScheduler.Run,
			SyncLoop:  uptimeSyncLoop.Run,
			Pruner:    uptimePruner.Run,
		})

		uptimeShutdown = func(waitCtx context.Context) error {
			select {
			case <-uptimeIngesterDone:
				return nil
			case <-waitCtx.Done():
				return fmt.Errorf("uptime pipeline drain timed out: %w", waitCtx.Err())
			}
		}

		// Re-seed the in-memory schedule immediately after a live backup
		// restore instead of waiting for the ~30s rescan self-heal (S6).
		backupService.SetUptimeRehydrator(uptimeScheduler)

		management.POST("/system/uptime/check", func(c *gin.Context) {
			enqueued, dropped := uptimeService.CheckAll()
			c.JSON(200, gin.H{"enqueued": enqueued, "dropped": dropped})
		})

		// caddyManager is already created early in Register() for use by settingsHandler

		// An upload or removal interrupted by a crash leaves temp or previous files in the data folder. They are cleared
		// before the database path is resolved, so the resolver sees the state the last completed change left.
		sweepGeoIPDataFolder(geoip.DataDatabasePath())

		// The GeoIP service always exists, even without a database file, so a database added later is loaded by
		// POST /security/geoip/reload and every consumer (including the proxy state) sees the same live service.
		geoipSvc := initGeoIPAtStartup(geoip.ResolveDatabasePath)
		caddyManager.SetGeoIPState(geoIPProxyState(geoipSvc))
		// The management access check decides country lists on Charon's own interface with the same database.
		cerb.SetGeoIPService(geoipSvc)
		settingsHandler.SetGeoIPService(geoipSvc)

		// Security Status
		securityHandler := handlers.NewSecurityHandlerWithDeps(cfg.Security, db, caddyManager, cerb).WithCrowdsecLifecycle(crowdsecHandler)
		securityHandler.SetGeoIPService(geoipSvc)
		securityHandler.SetPasswordAttemptGuard(authRateLimiter)

		// Notification bell alerts: country lists not enforced because no GeoIP database is usable.
		alertsSvc := alerts.NewService(securityHandler.GeoIPAlertSource(), securityHandler.GeoIPManagementAlertSource())
		management.GET("/notifications/alerts", handlers.NewAlertsHandler(alertsSvc).List)

		management.GET("/security/status", securityHandler.GetStatus)
		// Security Config management
		management.GET("/security/config", securityHandler.GetConfig)
		management.GET("/security/decisions", securityHandler.ListDecisions)
		management.GET("/security/rulesets", securityHandler.ListRuleSets)
		management.GET("/security/rate-limit/presets", securityHandler.GetRateLimitPresets)
		// GeoIP endpoints
		management.GET("/security/geoip/status", securityHandler.GetGeoIPStatus)
		// WAF exclusion endpoints
		management.GET("/security/waf/exclusions", securityHandler.GetWAFExclusions)

		securityAdmin := management.Group("/security")
		securityAdmin.Use(middleware.RequireRole(models.RoleAdmin))
		securityAdmin.GET("/login-protection", handlers.NewLoginProtectionHandler(authRateLimiter).Get)
		securityAdmin.POST("/config", securityHandler.UpdateConfig)
		securityAdmin.POST("/enable", securityHandler.Enable)
		securityAdmin.POST("/disable", securityHandler.Disable)
		securityAdmin.POST("/breakglass/generate", securityHandler.GenerateBreakGlass)
		securityAdmin.POST("/decisions", securityHandler.CreateDecision)
		securityAdmin.POST("/rulesets", securityHandler.UpsertRuleSet)
		securityAdmin.DELETE("/rulesets/:id", securityHandler.DeleteRuleSet)
		securityAdmin.POST("/geoip/reload", securityHandler.ReloadGeoIP)
		securityAdmin.POST("/geoip/lookup", securityHandler.LookupGeoIP)
		securityAdmin.POST("/geoip/database", securityHandler.ReplaceGeoIPDatabase)
		securityAdmin.DELETE("/geoip/database", securityHandler.RemoveGeoIPDatabase)
		securityAdmin.POST("/waf/exclusions", securityHandler.AddWAFExclusion)
		securityAdmin.DELETE("/waf/exclusions/:rule_id", securityHandler.DeleteWAFExclusion)
		// Proxy-layer trust list: read by management, changed by administrators only.
		trustedProxyHandler := handlers.NewTrustedProxyHandler(db, caddyManager, cfg.Security.TrustedProxies, cfg.Security.ACLMode)
		trustedProxyHandler.SetGeoIPService(geoipSvc)
		management.GET("/security/trusted-proxies", trustedProxyHandler.Get)
		securityAdmin.PUT("/trusted-proxies", trustedProxyHandler.Put)
		securityAdmin.DELETE("/trusted-proxies", trustedProxyHandler.Delete)
		// Access lists that protect Charon's own interface: read by management, changed by administrators only.
		managementAccessHandler := handlers.NewManagementAccessHandler(db, cfg.Security.ACLMode, cerb)
		managementAccessHandler.SetGeoIPService(geoipSvc)
		management.GET("/security/management-access", managementAccessHandler.Get)
		securityAdmin.PUT("/management-access", managementAccessHandler.Put)

		// Security module enable/disable endpoints (granular control)
		securityAdmin.POST("/acl/enable", securityHandler.EnableACL)
		securityAdmin.POST("/acl/disable", securityHandler.DisableACL)
		securityAdmin.PATCH("/acl", securityHandler.PatchACL) // E2E tests use PATCH
		securityAdmin.POST("/waf/enable", securityHandler.EnableWAF)
		securityAdmin.POST("/waf/disable", securityHandler.DisableWAF)
		securityAdmin.PATCH("/waf", securityHandler.PatchWAF) // E2E tests use PATCH
		securityAdmin.POST("/cerberus/enable", securityHandler.EnableCerberus)
		securityAdmin.POST("/cerberus/disable", securityHandler.DisableCerberus)
		securityAdmin.POST("/crowdsec/enable", securityHandler.EnableCrowdSec)
		securityAdmin.POST("/crowdsec/disable", securityHandler.DisableCrowdSec)
		securityAdmin.PATCH("/crowdsec", securityHandler.PatchCrowdSec) // E2E tests use PATCH
		securityAdmin.POST("/rate-limit/enable", securityHandler.EnableRateLimit)
		securityAdmin.POST("/rate-limit/disable", securityHandler.DisableRateLimit)
		securityAdmin.PATCH("/rate-limit", securityHandler.PatchRateLimit) // E2E tests use PATCH

		// CrowdSec process management and import
		crowdsecHandler.RegisterRoutes(managementAdmin)

		// Cancel a running preset install on shutdown so it rolls back from its snapshot; the drain is bounded by the
		// caller's grace period and startup recovery restores the snapshot if it runs out.
		// An emergency reset's engine stop is waited on in the same bounded drain.
		uptimeDrain := uptimeShutdown
		uptimeShutdown = func(waitCtx context.Context) error {
			jobsDone := make(chan struct{})
			go func() {
				defer close(jobsDone)
				crowdsecHandler.ShutdownApplyJobs()
				if err := crowdsecHandler.WaitResetStops(waitCtx); err != nil {
					logger.Log().Warn("crowdsec engine stop after an emergency reset did not finish within the grace period")
				}
			}()
			select {
			case <-jobsDone:
			case <-waitCtx.Done():
				logger.Log().Warn("crowdsec preset install did not finish rolling back within the grace period; startup recovery will restore it")
			}
			return uptimeDrain(waitCtx)
		}

		// NOTE: CrowdSec reconciliation now happens in main.go BEFORE HTTP server starts
		// This ensures proper initialization order and prevents race conditions
		// The log path follows CrowdSec convention: /var/log/caddy/access.log in production
		// or falls back to the configured storage directory for development
		accessLogPath := os.Getenv("CHARON_CADDY_ACCESS_LOG")
		if accessLogPath == "" {
			accessLogPath = "/var/log/caddy/access.log"
		}

		// Ensure log directory and file exist for LogWatcher
		// This prevents failures after container restart when log file doesn't exist yet
		if err := os.MkdirAll(filepath.Dir(accessLogPath), 0o750); err != nil { //nolint:gosec // G703: operator-configured path from CHARON_CADDY_ACCESS_LOG
			logger.Log().WithError(err).WithField("path", accessLogPath).Warn("Failed to create log directory for LogWatcher")
		}
		if _, err := os.Stat(accessLogPath); os.IsNotExist(err) { //nolint:gosec // G703: operator-configured path from CHARON_CADDY_ACCESS_LOG, read-only stat
			if f, err := os.Create(accessLogPath); err == nil { //nolint:gosec // G703: operator-configured path from CHARON_CADDY_ACCESS_LOG
				if closeErr := f.Close(); closeErr != nil {
					logger.Log().WithError(closeErr).Warn("Failed to close log file")
				}
				logger.Log().WithError(err).WithField("path", accessLogPath).Warn("Failed to create log file for LogWatcher")
			}
		}

		logWatcher := services.NewLogWatcher(accessLogPath)
		goTracked(background, func() {
			<-ctx.Done()
			logWatcher.Stop()
		})

		// Stats pipeline: ingester fan-out from LogWatcher, hub for WebSocket push.
		statsIngester := services.NewStatsIngester(db)
		logWatcher.RegisterIngester(statsIngester)
		// Blocked proxied-host requests reach the same notifier as management refusals.
		logWatcher.RegisterSecurityNotifier(securityEventNotifier)
		statsService := services.NewStatsService(db)
		statsWSHub := handlers.NewStatsWSHub()
		statsIngester.RegisterHub(statsWSHub)
		statsIngester.RegisterStatsService(statsService)

		goTracked(background, func() { statsWSHub.Run(ctx) })
		goTracked(background, func() { statsIngester.Run(ctx) })

		if err := logWatcher.Start(context.Background()); err != nil {
			logger.Log().WithError(err).Error("Failed to start security log watcher")
		} else {
			logger.Log().WithField("path", accessLogPath).Info("Security log watcher started - stats collection enabled")
		}
		cerberusLogsHandler := handlers.NewCerberusLogsHandler(logWatcher, wsTracker).WithOriginPolicy(browserOrigin, apiTrustedProxies).WithStreamQuota(streamQuota)
		management.GET("/cerberus/logs/ws", cerberusLogsHandler.LiveLogs)

		// Stats API routes (Issue #25)
		statsHandler := handlers.NewStatsHandlerFull(statsService, statsIngester, statsWSHub).WithOriginPolicy(browserOrigin, apiTrustedProxies).WithStreamQuota(streamQuota)
		management.GET("/stats/summary", statsHandler.GetStatsSummary)
		management.GET("/stats/top-hosts", statsHandler.GetTopHosts)
		management.GET("/stats/status-distribution", statsHandler.GetStatusDistribution)
		management.GET("/stats/traffic-volume", statsHandler.GetTrafficVolume)
		management.GET("/stats/cert-expiry", statsHandler.GetCertExpiry)
		management.GET("/stats/requests", statsHandler.GetRequests)
		management.GET("/stats/health", statsHandler.GetStatsHealth)
		management.GET("/stats/ws", statsHandler.StatsWS)

		// Access Lists
		accessListHandler := handlers.NewAccessListHandlerWithDeps(db, caddyManager).WithACLMode(cfg.Security.ACLMode)
		accessListHandler.SetGeoIPService(geoipSvc)
		// ACLs are a security control: reads + the non-persisting /:id/test
		// dry-run stay on management; create/update/delete are admin-only.
		management.GET("/access-lists/templates", accessListHandler.GetTemplates)
		management.GET("/access-lists", accessListHandler.List)
		management.POST("/access-lists", middleware.RequireRole(models.RoleAdmin), accessListHandler.Create)
		management.GET("/access-lists/:id", accessListHandler.Get)
		management.PUT("/access-lists/:id", middleware.RequireRole(models.RoleAdmin), accessListHandler.Update)
		management.DELETE("/access-lists/:id", middleware.RequireRole(models.RoleAdmin), accessListHandler.Delete)
		management.POST("/access-lists/:id/test", accessListHandler.TestIP)
		management.POST("/access-lists/self-check", middleware.RequireRole(models.RoleAdmin), accessListHandler.SelfCheck)

		// Security Headers. Reads + the three pure calculator POSTs (they do
		// not persist) stay on management so the role=user-reachable
		// SecurityHeaders page works; profile create/update/delete and
		// preset-apply are admin-only.
		securityHeadersHandler := handlers.NewSecurityHeadersHandler(db, caddyManager)
		securityHeaders := management.Group("/security/headers")
		securityHeaders.GET("/profiles", securityHeadersHandler.ListProfiles)
		securityHeaders.GET("/profiles/:uuid", securityHeadersHandler.GetProfile)
		securityHeaders.GET("/presets", securityHeadersHandler.GetPresets)
		securityHeaders.POST("/score", securityHeadersHandler.CalculateScore)
		securityHeaders.POST("/csp/validate", securityHeadersHandler.ValidateCSP)
		securityHeaders.POST("/csp/build", securityHeadersHandler.BuildCSP)
		securityHeadersAdmin := managementAdmin.Group("/security/headers")
		securityHeadersAdmin.POST("/profiles", securityHeadersHandler.CreateProfile)
		securityHeadersAdmin.PUT("/profiles/:uuid", securityHeadersHandler.UpdateProfile)
		securityHeadersAdmin.DELETE("/profiles/:uuid", securityHeadersHandler.DeleteProfile)
		securityHeadersAdmin.POST("/presets/apply", securityHeadersHandler.ApplyPreset)

		// Certificate routes
		// Use cfg.CaddyConfigDir + "/data" for cert service so we scan the actual Caddy storage
		// where ACME and certificates are stored (e.g. <CaddyConfigDir>/data).
		caddyDataDir := cfg.CaddyConfigDir + "/data"
		logger.Log().WithField("caddy_data_dir", caddyDataDir).Info("Using Caddy data directory for certificates scan")
		certService := services.NewCertificateService(caddyDataDir, db, secrets)
		certHandler := handlers.NewCertificateHandler(certService, backupService, notificationService)
		certHandler.SetDB(db)
		certHandler.SetPasswordAttemptGuard(authRateLimiter)

		// Encrypt legacy plaintext private keys. A failed run is rolled back
		// as a whole and retried on the next start.
		if err := certService.MigratePrivateKeys(); err != nil {
			logger.Log().WithError(err).Warn("Failed to migrate certificate private keys; retrying on next start")
		}

		// Certificate reads back the role=user-reachable Certificates page;
		// mutations and /export (returns private-key material) are admin-only.
		management.GET("/certificates", certHandler.List)
		management.POST("/certificates", middleware.RequireRole(models.RoleAdmin), certHandler.Upload)
		management.POST("/certificates/validate", middleware.RequireRole(models.RoleAdmin), certHandler.Validate)
		management.GET("/certificates/:uuid", certHandler.Get)
		management.PUT("/certificates/:uuid", middleware.RequireRole(models.RoleAdmin), certHandler.Update)
		management.POST("/certificates/:uuid/export", middleware.RequireRole(models.RoleAdmin), certHandler.Export)
		management.POST("/certificates/bulk-delete", middleware.RequireRole(models.RoleAdmin), certHandler.BulkDelete)
		management.DELETE("/certificates/:uuid", middleware.RequireRole(models.RoleAdmin), certHandler.Delete)

		// Start certificate expiry checker
		warningDays := 30
		if cfg.CertExpiryWarningDays > 0 {
			warningDays = cfg.CertExpiryWarningDays
		}
		goTracked(background, func() { certService.StartExpiryChecker(ctx, notificationService, warningDays) })

		// Proxy Hosts & Remote Servers
		proxyHostHandler := handlers.NewProxyHostHandler(db, caddyManager, notificationService, uptimeService)
		// Keep the certificates list's "in_use" flag fresh: without this, creating,
		// updating, or deleting a proxy host's certificate_id link doesn't invalidate
		// CertificateService's cache, and the delete-button's disabled/tooltip state
		// can be stale for up to the cache's scan TTL (5 minutes).
		// Sign-in gateway settings (#1395): the cookie domain and readiness. Eligibility on proxy host writes uses the same
		// service, configured with this deployment, so a split deployment refuses the gateway.
		forwardAuthService := services.NewForwardAuthService(db)
		forwardAuthService.SetDeployment(cfg.SingleContainer, cfg.HTTPPort)
		// Generated configs carry the gateway check only while the prerequisites hold. A read error counts as not ready.
		caddyManager.SetForwardAuthReady(func() bool {
			status, err := forwardAuthService.Status()
			return err == nil && status.Ready
		})
		// Hosts under the cookie domain strip the gateway cookie whether or not the gateway check is built. A read error leaves
		// the domain unset for that apply.
		caddyManager.SetForwardAuthCookieDomain(func() string {
			domain, err := forwardAuthService.CookieDomain()
			if err != nil {
				return ""
			}
			return domain
		})
		proxyHostHandler.SetForwardAuth(forwardAuthService)
		authHandler.SetForwardAuth(forwardAuthService)
		forwardAuthHandler := handlers.NewForwardAuthHandler(forwardAuthService, caddyManager)
		managementAdmin.GET("/security/forward-auth", forwardAuthHandler.Get)
		managementAdmin.PUT("/security/forward-auth", handlers.LimitSmallJSONBody(), forwardAuthHandler.Put)
		apiRateLimitHandler := handlers.NewAPIRateLimitHandler(db, cerb)
		managementAdmin.GET("/security/api-rate-limit", apiRateLimitHandler.Get)
		managementAdmin.PUT("/security/api-rate-limit", handlers.LimitSmallJSONBody(), apiRateLimitHandler.Put)
		proxyHostHandler.SetCertificateService(certService)
		proxyHostHandler.RegisterRoutes(management)
		hostIconHandler.RegisterManagementRoutes(management)

		proxyGroupHandler := handlers.NewProxyGroupHandler(db)
		proxyGroupHandler.RegisterRoutes(management)

		// Redirection Hosts (Issue #1367): peer resource to ProxyHost, same
		// management-tier access (globally-scoped, no tenant isolation, per
		// the security review in
		// docs/plans/archive/2026-09-23_redirection-hosts-1367_spec.md §3).
		redirectionHostHandler := handlers.NewRedirectionHostHandler(db, caddyManager)
		redirectionHostHandler.RegisterRoutes(management)

		remoteServerHandler := handlers.NewRemoteServerHandler(remoteServerService, notificationService)
		remoteServerHandler.SetUptimeService(uptimeService) // targeted monitor sync on CRUD (spec §3.1.3)
		remoteServerHandler.RegisterRoutes(management, managementAdmin)
	}

	// Caddy Manager already created above

	// Initial Caddy Config Sync
	// gate.ConfigDone is the maintenance gate's "config applied" signal (a nil
	// gate ignores it).
	goTracked(background, func() { applyInitialCaddyConfig(ctx, caddyManager, 30*time.Second, time.Second, gate.ConfigDone) })

	return Registered{
		UptimeShutdown: uptimeShutdown,
		CrowdSec:       handlers.LifecycleOrNil(crowdsecHandler),
		BrowserOrigin:  browserOrigin,
		background:     background,
		uptime:         uptimeService,
	}, nil
}

// startDatabaseMaintenance plans a database optimization and, when one is
// likely, marks the gate planned and starts the runner. A nil gate or an
// unreachable SQL handle means no maintenance.
func startDatabaseMaintenance(ctx context.Context, gate *dbmaint.Gate, db *gorm.DB, cfg config.Config) {
	if gate == nil {
		return
	}
	sqlDB, err := db.DB()
	if err != nil {
		logger.Log().WithError(err).Warn("Database optimization disabled: could not access the SQL handle")
		return
	}
	dbmaint.Start(ctx, dbmaint.StartParams{
		Gate:    gate,
		DB:      sqlDB,
		DBPath:  cfg.DatabasePath,
		EnvMode: cfg.DBCompactOnStart,
	})
}

// RegisterImportHandler wires up import routes with config dependencies.
// The returned SecurityService owns an audit worker; the caller closes it once the routes are no longer served.
func RegisterImportHandler(router *gin.Engine, db *gorm.DB, cfg config.Config, caddyBinary, importDir, mountPath string, browserOrigin *middleware.BrowserOriginGuard, caddyManager *caddy.Manager) *services.SecurityService {
	securityService := services.NewSecurityService(db)
	importHandler := handlers.NewImportHandlerWithDeps(db, caddyBinary, importDir, mountPath, securityService, caddyManager)
	if err := importHandler.SweepUploads(); err != nil {
		logger.Log().WithError(err).Warn("Could not apply import upload retention at start-up")
	}
	api := router.Group("/api/v1")
	authService := services.NewAuthService(db, cfg)
	authenticatedAdmin := api.Group("/")
	authenticatedAdmin.Use(middleware.AuthMiddleware(authService), middleware.EnforceCredentialPolicy(), middleware.RequireRole(models.RoleAdmin))
	authenticatedAdmin.Use(middleware.RequireSameOriginForBrowserAuth(browserOrigin))
	importHandler.RegisterRoutes(authenticatedAdmin)

	// NPM Import Handler - supports Nginx Proxy Manager export format
	npmImportHandler := handlers.NewNPMImportHandler(db)
	npmImportHandler.RegisterRoutes(authenticatedAdmin)

	// JSON Import Handler - supports both Charon and NPM export formats
	jsonImportHandler := handlers.NewJSONImportHandler(db)
	jsonImportHandler.RegisterRoutes(authenticatedAdmin)
	return securityService
}

// logStartupSetupCode logs the first-run setup code state exactly once. A generated
// code is printed so the operator can enter it. A preset comes from
// CHARON_SETUP_TOKEN and is never printed: the log only says where it came from.
// Nothing is logged when no setup is pending.
func logStartupSetupCode(issue services.SetupCodeIssue) {
	switch {
	case !issue.Pending:
		return
	case issue.Generated:
		logger.Log().Infof("Setup code: %s. Open Charon and enter it to create the first account.", issue.Code)
	default:
		logger.Log().Info("Setup code taken from CHARON_SETUP_TOKEN. Open Charon and enter it to create the first account.")
	}
}

// logAuthThrottlePolicy logs the effective sign-in throttle policy once at
// startup, and a WARN when the throttle is turned off.
func logAuthThrottlePolicy(st middleware.AuthRateLimitStatus) {
	logger.Log().Infof("auth throttle: login %d/%ds, session %d/%ds per client; trusted proxies: %d",
		st.Login.Requests, st.Login.WindowSeconds, st.Session.Requests, st.Session.WindowSeconds, st.TrustedProxyCount)
	if !st.Enabled {
		logger.Log().Warnf("auth throttle: disabled by %s=false; sign-in attempts are not limited per client",
			config.EnvAuthRateLimitEnabled)
	}
}

// precompressedPaths lists routes whose handlers already emit a gzip stream (tar.gz downloads).
// They must bypass the router-wide gzip middleware, otherwise the body is compressed twice
// and the downloaded archive cannot be extracted.
var precompressedPaths = []string{"/api/v1/admin/crowdsec/export"}

// compressionMiddleware returns the router-wide gzip middleware, skipping precompressed downloads.
func compressionMiddleware() gin.HandlerFunc {
	return gzip.Gzip(gzip.DefaultCompression, gzip.WithExcludedPaths(precompressedPaths))
}

// newChangelogService builds the What's New service. The CHARON_CHANGELOG_VERSION
// override is a dev-only hook and is ignored in production. An unversioned
// override is still applied (it turns What's New off, which is what local
// iteration with "dev" expects), but it is logged so it is not mistaken for a
// working override.
func newChangelogService(currentVersion, environment, override string) *changelog.Service {
	svc := changelog.NewService(currentVersion)
	if environment == "production" || override == "" {
		return svc
	}
	if version.IsUnversioned(override) {
		logger.Log().WithField("override", override).Warn("CHARON_CHANGELOG_VERSION is not a SemVer version; What's New is disabled for this build")
	}
	svc.SetCurrentVersion(override)
	return svc
}

// proxyConfigReapplier is the part of the caddy manager that re-generates and applies the proxy config.
type proxyConfigReapplier interface {
	ApplyConfig(ctx context.Context) error
}

// reapplyProxyConfig re-applies the proxy config with a bounded context. It runs
// on its own goroutine, so a slow Caddy never blocks an agent connection. A
// failure is logged; the next config apply tries again.
func reapplyProxyConfig(mgr proxyConfigReapplier) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := mgr.ApplyConfig(ctx); err != nil {
		logger.Log().WithError(err).Warn("re-apply proxy config after agent listener start failed")
	}
}

// backgroundReapply returns a hook that starts reapplyProxyConfig on its own
// goroutine, so the caller never waits for Caddy.
func backgroundReapply(mgr proxyConfigReapplier) func() {
	return func() { go reapplyProxyConfig(mgr) }
}

// warnUnrecognisedCerberusSwitches logs one warning per Cerberus switch key that holds a value other than true or false.
// Such a value reads as off everywhere; nothing is rewritten, and saving the Cerberus toggle stores a recognised value.
func warnUnrecognisedCerberusSwitches(db *gorm.DB) {
	keys, err := models.UnrecognisedCerberusSwitchKeys(db)
	if err != nil {
		logger.Log().WithError(err).Warn("Failed to check the Cerberus switch values — continuing startup")
		return
	}
	for _, key := range keys {
		logger.Log().WithField("setting_key", key).Warn("Cerberus switch holds a value other than true or false and reads as off; save the Cerberus toggle to store a recognised value")
	}
}
