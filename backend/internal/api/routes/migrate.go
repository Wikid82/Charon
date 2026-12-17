package routes

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// MigrateSchema creates or updates every table and index the server uses. It is the single model list shared by
// the server boot (before the CrowdSec startup check reads the schema), RegisterWithDeps, and the `charon migrate`
// command, so the three cannot drift apart.
//
// It is idempotent: on an up-to-date schema it only inspects the tables and issues no DDL, which the
// migrate_idempotent tests pin for both empty and previous-release databases.
// MigrateSchema runs migrateModels with reference enforcement paused on one pinned connection, then repairs stored rows
// that break a declared reference and turns enforcement back on (see database.MigrateWithIntegrity).
func MigrateSchema(db *gorm.DB) error {
	return database.MigrateWithIntegrity(db, migrateModels)
}

// migrateModels creates or updates every table and index. It must use only conn: the pool has one connection, and the
// connection is pinned for the duration of the migration.
func migrateModels(conn *gorm.DB) error {
	// The local network switch column is new on existing databases only when it is absent before AutoMigrate runs.
	// That absence is the one-time marker for the upgrade step after AutoMigrate.
	addingLocalNetworkColumn := conn.Migrator().HasTable(&models.AccessList{}) &&
		!conn.Migrator().HasColumn(&models.AccessList{}, "exclude_local_network")

	if err := conn.AutoMigrate(schemaModels()...); err != nil {
		return fmt.Errorf("auto migrate: %w", err)
	}

	if addingLocalNetworkColumn {
		if err := keepManagementCountryListsExcludingLocal(conn); err != nil {
			return err
		}
	}

	// Enforce the Web Push provider singleton invariant at the database level — a service-layer COUNT-then-INSERT
	// check alone is not atomic under concurrent requests.
	// IF NOT EXISTS makes this idempotent across restarts.
	if err := conn.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_webpush_singleton
		ON notification_providers(type) WHERE type = 'webpush'`).Error; err != nil {
		return fmt.Errorf("create webpush singleton index: %w", err)
	}

	return nil
}

// schemaModels returns every model GORM auto-migrates, in migration order. The order matters: a model must come after
// the models it references (for example ProxyGroup before ProxyHost).
func schemaModels() []any {
	return []any{
		&models.ProxyGroup{}, // must precede ProxyHost (FK dependency)
		&models.ProxyHost{},
		&models.ProxyHostIcon{}, // Proxy host launcher icon, one row per host (FK to ProxyHost)
		&models.Location{},
		&models.RedirectionHost{}, // Issue #1367: 301/302/307/308 redirect hosts (peer to ProxyHost)
		&models.CaddyConfig{},
		&models.RemoteServer{},
		&models.SSLCertificate{},
		&models.AccessList{},
		&models.SecurityHeaderProfile{},
		&models.User{},
		&models.Setting{},
		&models.ImportSession{},
		&models.Notification{},
		&models.NotificationProvider{},
		&models.WebPushSubscription{}, // Web Push subscriptions — FK to NotificationProvider (Type="webpush")
		&models.NotificationTemplate{},
		&models.NotificationConfig{},
		&models.UptimeMonitor{},
		&models.UptimeHeartbeat{},
		&models.UptimeHost{},
		&models.UptimeNotificationEvent{},
		&models.Domain{},
		&models.SecurityConfig{},
		&models.SecurityDecision{},
		&models.SecurityAudit{},
		&models.SecurityRuleSet{},
		&models.UserPermittedHost{}, // Join table for user permissions
		&models.CrowdsecPresetEvent{},
		&models.CrowdsecConsoleEnrollment{},
		&models.CrowdsecApplyJob{},
		&models.EmergencyToken{}, // Database-backed emergency tokens (the server's token API depends on this table)
		&models.DNSProvider{},
		&models.DNSProviderCredential{}, // Multi-credential support (Phase 3)
		&models.Plugin{},                // Phase 5: DNS provider plugins
		&models.ManualChallenge{},       // Phase 1: Manual DNS challenges
		&models.CrowdSecWhitelist{},     // Issue #939: CrowdSec IP whitelist management
		&models.TunnelConfig{},          // Issue #368: Hecate tunnel provider configs
		&models.OrthrusAgent{},          // Issue #369: Orthrus reverse-proxy agent registry
		&models.RequestLog{},            // Issue #25: Enhanced dashboard statistics
		&models.CustomTheme{},           // User-created named color-scheme themes
		&models.RemoteStorageTarget{},   // Issue #32: S3/SFTP remote backup targets
		&models.BackupRecord{},          // Issue #32: backup history (must precede BackupRemoteCopy FK)
		&models.BackupRemoteCopy{},      // Issue #32: per-target remote upload status
		&models.BackupJob{},             // Async Backup/Restore Jobs: tracks in-flight create/restore jobs
		&models.EncryptionKeyVersion{},  // Encryption key registry: stable version per configured key
	}
}

// keepManagementCountryListsExcludingLocal runs the one-time upgrade step for country allow-lists that protect Charon's
// own interface: they keep refusing local network addresses. It names the lists it changed in one passive Info line.
func keepManagementCountryListsExcludingLocal(conn *gorm.DB) error {
	names, err := services.KeepManagementCountryListsExcludingLocal(conn)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		logger.Log().WithField("lists", names).Info("Country allow-lists protecting Charon's own interface refuse local network visitors; turn on Allow local network visitors to change this")
	}
	return nil
}
