package services

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/robfig/cron/v3"
	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/dbmaint"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/util"
	"github.com/styxworks/charon/backend/internal/version"
	"gorm.io/gorm"
)

// Sentinel errors surfaced by CreateBackupWithOptions / RestoreBackupSafe so
// handlers can map them to specific HTTP status codes / error_codes (spec
// §3.3, §3.10) via errors.Is rather than fragile string matching.
var (
	// ErrInsufficientSpace is returned when GetAvailableSpace() is below 2x
	// the current database size (spec §3.10 disk-full precheck).
	ErrInsufficientSpace = errors.New("insufficient disk space for backup")
	// ErrBackupInProgress is returned when a create/restore is already
	// running and BackupService.mu could not be acquired immediately (spec
	// §3.10 concurrency guard).
	ErrBackupInProgress = errors.New("another backup or restore is in progress")
	// ErrPassphraseRequired is returned by RestoreBackupSafe when the
	// archive is age-encrypted but no passphrase was supplied.
	ErrPassphraseRequired = errors.New("passphrase is required to restore this backup")
	// ErrPassphraseInvalid is returned when age decryption fails, most
	// commonly because the supplied passphrase is wrong.
	ErrPassphraseInvalid = errors.New("passphrase is invalid for this backup")
	// ErrBackupValidationFailed covers manifest/checksum/format validation
	// failures (spec §3.5 step V) — nothing is mutated when this is
	// returned.
	ErrBackupValidationFailed = errors.New("backup validation failed")
	// ErrNewerBackupFormat is returned when a manifest declares a
	// format_version greater than the version this build understands.
	ErrNewerBackupFormat = errors.New("backup created by a newer Charon version")
	// ErrRestoreUnrecoverable is returned by RestoreBackupSafe when the live
	// rehydrate could not be applied (A2) AND the durable pending-restore
	// fallback (F3) also failed to persist — spec §3.5's guarantee that a
	// restore either completes live or is durably queued for next-boot is
	// broken, so this must never be reported as success (audit finding C1).
	// The pre-restore safety backup (S1) still exists on disk and is named
	// in the wrapped error for manual recovery.
	ErrRestoreUnrecoverable = errors.New("restore could not be completed and no recovery mechanism succeeded")
	// ErrDatabaseCorrupted is returned by the pre-flight integrity check
	// (checkDatabaseIntegrity, this plan's §3.9) when a dedicated-connection
	// PRAGMA quick_check fails before a VACUUM INTO snapshot is attempted,
	// and also by backupErrorCode's classification of a raw VACUUM INTO
	// failure via database.IsCorruptionError (§2.5) for defense-in-depth
	// (the pre-check should catch this first, but a TOCTOU corruption event
	// between the check and the VACUUM INTO must still be classified
	// correctly, not surfaced as an unclassified 500).
	ErrDatabaseCorrupted = errors.New("database integrity check failed; the backup was not created")
	// ErrBackupNotFound is returned synchronously by StartRestoreJob (before
	// any job row is created) when the requested filename does not exist in
	// BackupDir — preserves today's synchronous 404 behavior
	// (backup_handler.go's respondRestoreError os.IsNotExist branch) now
	// that the equivalent os.Stat inside validateBackupArchive runs inside
	// the async job for every other purpose (this plan's §3.2.2/§3.3.1).
	ErrBackupNotFound = errors.New("backup not found")
)

func quoteSQLiteIdentifier(identifier string) (string, error) {
	if identifier == "" {
		return "", fmt.Errorf("sqlite identifier is empty")
	}

	for _, character := range identifier {
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '_' {
			continue
		}
		return "", fmt.Errorf("sqlite identifier contains invalid characters: %s", identifier)
	}

	return `"` + identifier + `"`, nil
}

// errRestoreColumnsDiffer reports that a restored table does not have the same
// set of columns as the live table, so its rows cannot be copied by name.
var errRestoreColumnsDiffer = errors.New("the backup's columns for this table differ from this version's; the restore finishes after a restart")

// restoreCopyColumns returns table's quoted column names in the live order
// when the restored copy (attached as restore_src) has the same set of
// columns, compared case-insensitively. Otherwise it returns errRestoreColumnsDiffer.
func restoreCopyColumns(tx *gorm.DB, table string) ([]string, error) {
	var liveNames, restoredNames []string
	if err := tx.Raw(`SELECT name FROM pragma_table_info(?, 'main') ORDER BY cid`, table).Scan(&liveNames).Error; err != nil {
		return nil, fmt.Errorf("list live columns: %w", err)
	}
	if err := tx.Raw(`SELECT name FROM pragma_table_info(?, 'restore_src') ORDER BY cid`, table).Scan(&restoredNames).Error; err != nil {
		return nil, fmt.Errorf("list restored columns: %w", err)
	}
	if !sameColumnSet(liveNames, restoredNames) {
		return nil, errRestoreColumnsDiffer
	}

	quoted := make([]string, 0, len(liveNames))
	for _, name := range liveNames {
		quotedName, err := quoteSQLiteIdentifier(name)
		if err != nil {
			return nil, fmt.Errorf("quote column name: %w", err)
		}
		quoted = append(quoted, quotedName)
	}
	return quoted, nil
}

// sameColumnSet reports whether a and b hold the same column names, ignoring
// order and case (SQLite column names are case-insensitive).
func sameColumnSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, name := range a {
		counts[strings.ToLower(name)]++
	}
	for _, name := range b {
		key := strings.ToLower(name)
		if counts[key] == 0 {
			return false
		}
		counts[key]--
	}
	return true
}

// SafeJoinPath sanitizes and validates file paths to prevent directory traversal attacks.
// It ensures the resulting path is within the base directory.
func SafeJoinPath(baseDir, userPath string) (string, error) {
	// Clean the user-provided path
	cleanPath := filepath.Clean(userPath)

	// Reject absolute paths
	if filepath.IsAbs(cleanPath) {
		return "", fmt.Errorf("absolute paths not allowed: %s", cleanPath)
	}

	// Reject parent directory references
	if strings.Contains(cleanPath, "..") {
		return "", fmt.Errorf("parent directory traversal not allowed: %s", cleanPath)
	}

	// Join with base directory
	fullPath := filepath.Join(baseDir, cleanPath)

	// Verify the resolved path is still within base directory
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve base directory: %w", err)
	}

	absPath, err := filepath.Abs(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve file path: %w", err)
	}

	// Ensure path is within base directory (handles symlinks)
	if !strings.HasPrefix(absPath+string(filepath.Separator), absBase+string(filepath.Separator)) {
		return "", fmt.Errorf("path escape attempt detected: %s", userPath)
	}

	return fullPath, nil
}

type BackupService struct {
	DataDir          string
	BackupDir        string
	DatabaseName     string
	Cron             *cron.Cron
	createBackupOpts func(BackupOptions) (*models.BackupRecord, error)
	cleanupOld       func(int) (int, error)

	// restoreFixups are the data fix-ups that run after a live restore, in registration order (AddRestoreFixup).
	restoreFixups []restoreFixup

	// CrowdSecDir is the source directory backed up into the archive's
	// crowdsec/** entries (spec §3.2). Wiring into the create path happens in
	// Commit 3; this commit only threads the field through the constructor.
	CrowdSecDir string

	// db and secrets are threaded through so Commit 3's manifest
	// (EncryptionKeyRequired), settings-driven reschedule, and
	// remote-upload/BackupRecord persistence have what they need without a
	// second constructor-signature change. secrets is nilable — backups
	// are unencrypted by default and when CHARON_ENCRYPTION_KEY is unset.
	db      *gorm.DB
	secrets crypto.VersionedCipher

	// scheduleEntry identifies the cron.Cron entry created at construction so
	// a future Reschedule (Commit 3) can cron.Remove it before re-adding.
	scheduleEntry cron.EntryID

	// mu serializes create/restore operations (spec §3.10 concurrency guard).
	mu sync.Mutex

	// maintenance defers scheduled backups while the database is being
	// optimized (GH #1422). maintenanceCtx is the application context so the
	// run-after-release waiter exits on shutdown; deferredPending guards the
	// single waiter.
	maintenance     MaintenanceDeferrer
	maintenanceCtx  context.Context
	deferredPending atomic.Bool

	// uploadCtx/uploadCancel/uploadWG track remote-upload goroutines so
	// Stop() can cancel in-flight uploads and wait for them rather than
	// orphaning them at shutdown (spec §3.7).
	uploadCtx    context.Context
	uploadCancel context.CancelFunc
	uploadWG     sync.WaitGroup

	// jobWG tracks in-flight async create/restore job goroutines (this
	// plan's §3.3.1 — Async Backup/Restore Jobs). Deliberately no
	// jobCtx/jobCancel: unlike remote uploads (safe to cancel mid-transfer),
	// a create/restore job interrupted mid-filepath.Walk/mid-
	// unzipWithSkipManifest could leave a partially-written archive or
	// partially-restored DataDir. Stop() waits for in-flight jobs to finish
	// rather than cancelling them (documented risk, RISK-001).
	jobWG sync.WaitGroup

	// securityService is used by the job goroutine to write a
	// SecurityAudit row on a permission-denied failure — a gin.Context is
	// not available from a background goroutine, so the request-scoped
	// fields logPermissionAudit would normally read are captured up front
	// into a RequestAuditInfo by the handler instead (this plan's §3.3.1).
	// Nilable, wired once via SetSecurityService from routes.go; a nil
	// value makes the audit-log call a no-op, matching
	// logPermissionAudit's own guard.
	securityService *SecurityService

	// remoteUploadHook is invoked (in a tracked goroutine) after a backup is
	// successfully created, so enabled remote targets receive a copy. Wired
	// by routes.go via SetRemoteUploadHook; nil is a no-op (many unit tests
	// construct a BackupService with no remote storage wiring at all).
	remoteUploadHook RemoteUploadHook

	// caddyReloader triggers a Caddy config reload after a restore (spec
	// §3.5 step R1). Nilable — many unit tests construct a BackupService
	// without a Caddy manager, in which case restore simply skips R1 and
	// reports caddy_reloaded=false.
	caddyReloader CaddyReloader

	// encryptionRehydrator re-registers encryption keys after a live restore
	// (see SetEncryptionRehydrator). Nilable when no key is configured.
	encryptionRehydrator EncryptionRehydrator

	// uptimeRehydrator re-seeds the uptime scheduler's in-memory schedule +
	// debounce maps after a live DB restore so it does not wait ~30s for the
	// rescan self-heal (spec §3.9 / S6). Nilable — satisfied by
	// *services.UptimeScheduler, wired from routes.go.
	uptimeRehydrator UptimeRehydrator

	// remoteTargetRehydrator re-applies the remote backup target fixes to the rows of a live-restored database.
	// Nilable; wired from routes.go.
	remoteTargetRehydrator RemoteTargetRehydrator

	// browserOriginRefresher rebuilds the cross-origin check after a live DB restore, because the check reads the public
	// address only when it is refreshed. Nilable — satisfied by *middleware.BrowserOriginGuard, wired from routes.go.
	browserOriginRefresher BrowserOriginRefresher
}

// BrowserOriginRefresher is the minimal interface RestoreBackupSafe needs from the cross-origin guard: rebuild the
// trusted public address from the live database.
type BrowserOriginRefresher interface {
	Refresh() error
}

// SetBrowserOriginRefresher wires the post-restore cross-origin check refresh hook.
func (s *BackupService) SetBrowserOriginRefresher(r BrowserOriginRefresher) {
	s.browserOriginRefresher = r
}

// RemoteUploadHook is invoked after CreateBackupWithOptions successfully
// persists a BackupRecord, so enabled remote storage targets can receive a
// copy of the new archive (spec §3.7). Implementations must respect ctx
// cancellation (BackupService.Stop cancels uploadCtx at shutdown).
type RemoteUploadHook func(ctx context.Context, record *models.BackupRecord)

// CaddyReloader is the minimal interface RestoreBackupSafe needs from the
// Caddy manager (spec §3.5 step R1) — satisfied by *caddy.Manager's
// ApplyConfig without importing the caddy package here (avoids an import
// cycle: caddy already imports services in some builds).
type CaddyReloader interface {
	ApplyConfig(ctx context.Context) error
}

// SetRemoteUploadHook wires the remote-storage upload trigger. Called once
// from routes.go after both BackupService and the remote storage
// orchestration are constructed.
func (s *BackupService) SetRemoteUploadHook(hook RemoteUploadHook) {
	s.remoteUploadHook = hook
}

// SetCaddyReloader wires the post-restore Caddy reload hook (spec §3.5 R1).
func (s *BackupService) SetCaddyReloader(reloader CaddyReloader) {
	s.caddyReloader = reloader
}

// EncryptionRehydrator re-registers the encryption keys after a live restore has
// replaced the key registry, so the restored secrets stay readable without a restart.
type EncryptionRehydrator interface {
	Rehydrate(ctx context.Context) error
}

// SetEncryptionRehydrator wires the post-restore encryption key hook. It runs
// only after a successful live rehydrate, before the Caddy reload.
func (s *BackupService) SetEncryptionRehydrator(r EncryptionRehydrator) {
	s.encryptionRehydrator = r
}

// UptimeRehydrator is the minimal interface RestoreBackupSafe needs from the
// uptime scheduler: re-run cold-start hydration + re-seed the pool debounce
// maps from the just-restored DB (spec §3.9 / S6).
type UptimeRehydrator interface {
	Rehydrate(ctx context.Context)
}

// SetUptimeRehydrator wires the post-restore uptime-schedule rehydrate hook.
func (s *BackupService) SetUptimeRehydrator(r UptimeRehydrator) {
	s.uptimeRehydrator = r
}

// RemoteTargetRehydrator is the minimal interface RestoreBackupSafe needs from the remote backup targets: re-apply
// the start-up fixes to the restored target rows (the WebDAV HTTPS flag backfill, D-36-17).
type RemoteTargetRehydrator interface {
	Rehydrate(ctx context.Context) error
}

// SetRemoteTargetRehydrator wires the post-restore remote-target hook. Satisfied by *BackupRemoteService.
func (s *BackupService) SetRemoteTargetRehydrator(r RemoteTargetRehydrator) {
	s.remoteTargetRehydrator = r
}

// RequestAuditInfo carries the request-scoped values a Start*Job goroutine
// needs to write a permission-denied SecurityAudit row from inside the job
// (where no gin.Context is available) — captured synchronously by the
// handler, from the exact same gin.Context fields
// handlers.logPermissionAudit already reads today (the caller identity,
// c.ClientIP(), c.Request.UserAgent()). Admin is not carried here —
// Create/Restore are already requireAdmin-gated before a Start*Job call is
// reached, so it is always true in this context.
type RequestAuditInfo struct {
	Actor     string
	IPAddress string
	UserAgent string
}

// SetSecurityService wires the security-audit-logging dependency (mirrors
// the existing SetCaddyReloader/SetRemoteUploadHook pattern) — nilable,
// wired once from routes.go. A nil securityService makes the job
// goroutine's audit-log call a no-op, matching logPermissionAudit's own
// `if securityService == nil { return }` guard.
func (s *BackupService) SetSecurityService(svc *SecurityService) {
	s.securityService = svc
}

func checkpointSQLiteDatabase(dbPath string) error {
	db, err := sql.Open(sqlite.DriverName, dbPath)
	if err != nil {
		return fmt.Errorf("open sqlite database for checkpoint: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()

	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("checkpoint sqlite wal: %w", err)
	}

	return nil
}

func createSQLiteSnapshot(dbPath string) (snapshotPath string, cleanup func(), err error) {
	db, err := sql.Open(sqlite.DriverName, dbPath)
	if err != nil {
		return "", nil, fmt.Errorf("open sqlite database for snapshot: %w", err)
	}
	defer func() {
		_ = db.Close()
	}()

	tmpFile, err := os.CreateTemp("", "charon-backup-snapshot-*.db")
	if err != nil {
		return "", nil, fmt.Errorf("create sqlite snapshot file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if closeErr := tmpFile.Close(); closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", nil, fmt.Errorf("close sqlite snapshot file: %w", closeErr)
	}

	if _, err := db.Exec("VACUUM INTO ?", tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", nil, fmt.Errorf("vacuum into sqlite snapshot: %w", err)
	}

	cleanup = func() {
		_ = os.Remove(tmpPath)
	}

	return tmpPath, cleanup, nil
}

// checkDatabaseIntegrity runs a fast PRAGMA quick_check on dbPath via its
// own dedicated connection (never the caller's shared pool — mirrors
// database.runQuickCheck's rationale: a corruption scan must not block the
// app's single-connection pool). Returns ErrDatabaseCorrupted wrapping the
// PRAGMA result if it isn't exactly "ok" (this plan's §3.9). Reuses
// database.CheckIntegrityDedicated (§2.5d/§3.9, commit 3) rather than
// duplicating the dedicated-connection logic a second time.
func checkDatabaseIntegrity(dbPath string) error {
	healthy, message := database.CheckIntegrityDedicated(dbPath)
	if !healthy {
		return fmt.Errorf("%w: %s", ErrDatabaseCorrupted, message)
	}
	return nil
}

type BackupFile struct {
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
	Time     time.Time `json:"time"`
}

// NewBackupService constructs a BackupService. db and enc are nilable: many
// unit tests and standalone tooling construct a BackupService without a live
// database or without CHARON_ENCRYPTION_KEY configured, and those remain
// supported — behavior identical to v1 in that case. When db is non-nil, any
// legacy backup.interval/backup.retention Setting rows are translated to the
// canonical backup.* keys and removed (see migrateLegacyBackupSettings); this
// is best-effort and logged, never fatal to construction.
func NewBackupService(cfg *config.Config, db *gorm.DB, secrets crypto.VersionedCipher) *BackupService {
	// Ensure backup directory exists
	backupDir := filepath.Join(filepath.Dir(cfg.DatabasePath), "backups")
	// Use 0700 for backup directory (contains complete database dumps with sensitive data)
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		logger.Log().WithError(err).Error("Failed to create backup directory")
	}

	uploadCtx, uploadCancel := context.WithCancel(context.Background())

	s := &BackupService{
		DataDir:      filepath.Dir(cfg.DatabasePath), // e.g. /app/data
		BackupDir:    backupDir,
		DatabaseName: filepath.Base(cfg.DatabasePath),
		CrowdSecDir:  cfg.Security.CrowdSecConfigDir,
		Cron:         cron.New(),
		db:           db,
		secrets:      secrets,
		uploadCtx:    uploadCtx,
		uploadCancel: uploadCancel,
	}
	s.createBackupOpts = s.CreateBackupWithOptions
	s.cleanupOld = s.CleanupOldBackups

	// defaultScheduleCron is used until/unless a persisted backup.schedule_cron
	// setting is found below (spec §3.4.4).
	scheduleCron := defaultScheduleCron

	if db != nil {
		if migrateErr := migrateLegacyBackupSettings(db); migrateErr != nil {
			logger.Log().WithError(migrateErr).Warn("Failed to migrate legacy backup settings")
		}

		if persisted, ok := readBackupSettingString(db, SettingKeyBackupScheduleCron); ok && strings.TrimSpace(persisted) != "" {
			if _, parseErr := cron.ParseStandard(persisted); parseErr == nil {
				scheduleCron = persisted
			} else {
				logger.Log().WithError(parseErr).WithField("cron", util.SanitizeForLog(persisted)).
					Warn("Ignoring invalid persisted backup.schedule_cron, using default")
			}
		}

		if reconcileErr := reconcileStuckUploadingCopies(db); reconcileErr != nil {
			logger.Log().WithError(reconcileErr).Warn("Failed to reconcile stuck remote upload copies")
		}

		if reconcileErr := reconcileStuckBackupJobs(db); reconcileErr != nil {
			logger.Log().WithError(reconcileErr).Warn("Failed to reconcile stuck backup jobs")
		}
	}

	entryID, err := s.Cron.AddFunc(scheduleCron, s.RunScheduledBackup)
	if err != nil {
		logger.Log().WithError(err).Error("Failed to schedule backup")
	}
	s.scheduleEntry = entryID
	// Note: Cron scheduler must be explicitly started via Start() method

	return s
}

// DefaultBackupRetention is the number of backups to keep during cleanup.
const DefaultBackupRetention = 7

// Start starts the cron scheduler for automatic backups.
// Must be called after NewBackupService() to enable scheduled backups.
func (s *BackupService) Start() {
	s.Cron.Start()
	logger.Log().Info("Backup service cron scheduler started")
}

// Stop gracefully shuts down the cron scheduler.
// Waits for any running backup jobs to complete.
func (s *BackupService) Stop() {
	ctx := s.Cron.Stop()
	<-ctx.Done()

	if s.uploadCancel != nil {
		s.uploadCancel()
	}
	s.uploadWG.Wait()
	// No cancellation signal is sent for in-flight create/restore jobs
	// (jobWG) — see the field's doc comment: an interrupted mid-archive/
	// mid-restore job could leave a partially-written file. Stop() waits
	// for them to finish instead (RISK-001).
	s.jobWG.Wait()

	logger.Log().Info("Backup service cron scheduler stopped")
}

// Reschedule replaces the cron entry driving RunScheduledBackup with one
// using cronSpec, validated via cron.ParseStandard (spec §3.2/§3.4.4). It is
// safe to call whether or not the scheduler has been Start()ed yet.
func (s *BackupService) Reschedule(cronSpec string) error {
	if _, err := cron.ParseStandard(cronSpec); err != nil {
		return fmt.Errorf("invalid cron schedule %q: %w", cronSpec, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.scheduleEntry != 0 {
		s.Cron.Remove(s.scheduleEntry)
	}

	entryID, err := s.Cron.AddFunc(cronSpec, s.RunScheduledBackup)
	if err != nil {
		return fmt.Errorf("schedule backup cron %q: %w", cronSpec, err)
	}
	s.scheduleEntry = entryID
	return nil
}

func (s *BackupService) RunScheduledBackup() {
	if s.deferForMaintenance() {
		return
	}
	logger.Log().Info("Starting scheduled backup")
	createBackupOpts := s.CreateBackupWithOptions
	if s.createBackupOpts != nil {
		createBackupOpts = s.createBackupOpts
	}

	opts, err := s.resolveAutomaticBackupOptions("scheduled")
	if err != nil {
		logger.Log().WithError(err).Error("Scheduled backup: failed to resolve encryption settings")
		return
	}

	// Retention runs inside the create path (applyRetentionLocked), so the
	// scheduled run needs no separate prune step.
	if record, err := createBackupOpts(opts); err != nil {
		logger.Log().WithError(err).Error("Scheduled backup failed")
	} else {
		logger.Log().WithField("backup", record.Filename).Info("Scheduled backup created")
	}
}

// MaintenanceDeferrer is the small view of the database maintenance gate the
// backup service needs; *dbmaint.Gate satisfies it.
type MaintenanceDeferrer interface {
	// Deferring reports whether background work must wait for maintenance.
	Deferring() bool
	// WaitReleased blocks until maintenance released its hold and returns true,
	// or returns false when ctx ends first.
	WaitReleased(ctx context.Context) bool
}

// SetMaintenanceDeferrer makes scheduled backups wait while d defers. ctx is
// the application context that bounds the run-after-release waiter. Call it
// before Start.
func (s *BackupService) SetMaintenanceDeferrer(ctx context.Context, d MaintenanceDeferrer) {
	s.maintenance, s.maintenanceCtx = d, ctx
}

// deferForMaintenance postpones a scheduled backup that falls inside a
// maintenance window. The backup is deferred, not dropped: one waiter (however
// many cron ticks arrive) runs it after the gate is released. It reports
// whether the backup was deferred.
func (s *BackupService) deferForMaintenance() bool {
	if s.maintenance == nil || !s.maintenance.Deferring() {
		return false
	}
	if !s.deferredPending.CompareAndSwap(false, true) {
		logger.Log().Info("Scheduled backup deferred: database optimization is pending; a deferred backup is already waiting")
		return true
	}
	logger.Log().Info("Scheduled backup deferred until the database optimization has finished")
	go func() {
		defer s.deferredPending.Store(false)
		if s.maintenance.WaitReleased(s.maintenanceCtx) {
			s.RunScheduledBackup()
		}
	}()
	return true
}

// maxPreDeleteBackups caps the pre_delete safety backups among themselves
// (GitHub #2127). They are not counted toward the regular retention count, so
// a burst of certificate deletes cannot evict user backups.
const maxPreDeleteBackups = DefaultBackupRetention

// CleanupOldBackups prunes local archives to keep regular backups and
// maxPreDeleteBackups pre_delete safety backups, newest first. pre_restore
// archives and archives with an uploading remote copy are never pruned.
// Returns the number of deleted backups. Record lookup failures abort the
// prune, because without record types a pre_restore archive cannot be told
// apart from a regular one.
func (s *BackupService) CleanupOldBackups(keep int) (int, error) {
	if keep < 1 {
		keep = 1 // Always keep at least one backup
	}

	backups, err := s.ListBackups()
	if err != nil {
		return 0, fmt.Errorf("list backups for cleanup: %w", err)
	}

	names := make([]string, 0, len(backups))
	for _, b := range backups {
		names = append(names, b.Filename)
	}
	types, err := s.backupRecordTypes(names)
	if err != nil {
		return 0, fmt.Errorf("load backup record types for cleanup: %w", err)
	}
	uploading, err := s.uploadingBackupFilenames(names)
	if err != nil {
		return 0, fmt.Errorf("load uploading remote copies for cleanup: %w", err)
	}

	// ListBackups returns newest first, so each set keeps its leading entries.
	var regular, preDelete []BackupFile
	for _, b := range backups {
		if _, busy := uploading[b.Filename]; busy {
			continue
		}
		switch types[b.Filename] {
		case "pre_restore":
			// Restore safety archives never auto-expire (spec §3.5 S1).
		case "pre_delete":
			preDelete = append(preDelete, b)
		default:
			regular = append(regular, b)
		}
	}

	return s.pruneOldest(regular, keep) + s.pruneOldest(preDelete, maxPreDeleteBackups), nil
}

// pruneOldest deletes every entry of newestFirst past the first keep and
// returns how many were removed. A failed delete is logged and skipped.
func (s *BackupService) pruneOldest(newestFirst []BackupFile, keep int) int {
	if len(newestFirst) <= keep {
		return 0
	}
	deleted := 0
	for _, backup := range newestFirst[keep:] {
		if err := s.DeleteBackupAndRecords(backup.Filename); err != nil {
			logger.Log().WithError(err).WithField("filename", util.SanitizeForLog(backup.Filename)).Warn("Failed to delete old backup")
			continue
		}
		deleted++
		logger.Log().WithField("filename", util.SanitizeForLog(backup.Filename)).Debug("Deleted old backup")
	}
	return deleted
}

// backupRecordTypes maps each of filenames that has a BackupRecord to its
// Type, using one query. Files without a record are absent from the map. A
// nil database yields an empty map.
func (s *BackupService) backupRecordTypes(filenames []string) (map[string]string, error) {
	types := make(map[string]string, len(filenames))
	if s.db == nil || len(filenames) == 0 {
		return types, nil
	}
	var records []models.BackupRecord
	if err := s.db.Select("filename", "type").Where("filename IN ?", filenames).Find(&records).Error; err != nil {
		return nil, fmt.Errorf("query backup records: %w", err)
	}
	for _, record := range records {
		types[record.Filename] = record.Type
	}
	return types, nil
}

// uploadingBackupFilenames returns the subset of filenames whose archive has
// a BackupRemoteCopy in status "uploading", using one query. A nil database
// yields an empty set.
func (s *BackupService) uploadingBackupFilenames(filenames []string) (map[string]struct{}, error) {
	busy := make(map[string]struct{})
	if s.db == nil || len(filenames) == 0 {
		return busy, nil
	}
	var uploading []string
	err := s.db.Model(&models.BackupRemoteCopy{}).
		Joins("JOIN backup_records ON backup_records.id = backup_remote_copies.backup_record_id").
		Where("backup_remote_copies.status = ? AND backup_records.filename IN ?", "uploading", filenames).
		Pluck("backup_records.filename", &uploading).Error
	if err != nil {
		return nil, fmt.Errorf("query uploading remote copies: %w", err)
	}
	for _, filename := range uploading {
		busy[filename] = struct{}{}
	}
	return busy, nil
}

// retentionCount returns the configured regular backup retention count
// (backup.retention_count), defaulting to DefaultBackupRetention and never
// below 1.
func (s *BackupService) retentionCount() int {
	count := readBackupSettingInt(s.db, SettingKeyBackupRetentionCount, DefaultBackupRetention)
	if count < 1 {
		return 1
	}
	return count
}

// applyRetentionLocked prunes regular backups to the configured count after
// justCreated was written. Callers must hold s.mu, so pruning cannot race a
// restore reading an archive. Failures are logged and never fail the backup
// (GitHub #2127). The newest-first ordering in CleanupOldBackups keeps
// justCreated, since the retention count is at least 1.
func (s *BackupService) applyRetentionLocked(justCreated string) {
	cleanup := s.cleanupOld
	if cleanup == nil {
		cleanup = s.CleanupOldBackups
	}
	deleted, err := cleanup(s.retentionCount())
	if err != nil {
		logger.Log().WithError(err).WithField("backup", util.SanitizeForLog(justCreated)).Warn("Failed to apply backup retention")
		return
	}
	if deleted > 0 {
		logger.Log().WithField("deleted_count", deleted).WithField("backup", util.SanitizeForLog(justCreated)).Info("Pruned backups beyond retention")
	}
}

// GetLastBackupTime returns the timestamp of the most recent backup, or zero if none exist.
func (s *BackupService) GetLastBackupTime() (time.Time, error) {
	backups, err := s.ListBackups()
	if err != nil {
		return time.Time{}, err
	}

	if len(backups) == 0 {
		return time.Time{}, nil
	}

	// ListBackups returns sorted newest first
	return backups[0].Time, nil
}

// ListBackups returns all backup files sorted by time (newest first)
func (s *BackupService) ListBackups() ([]BackupFile, error) {
	entries, err := os.ReadDir(s.BackupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []BackupFile{}, nil
		}
		return nil, err
	}

	var backups []BackupFile
	for _, entry := range entries {
		if !entry.IsDir() && isBackupArchiveFilename(entry.Name()) {
			info, err := entry.Info()
			if err != nil {
				continue
			}
			backups = append(backups, BackupFile{
				Filename: entry.Name(),
				Size:     info.Size(),
				Time:     info.ModTime(),
			})
		}
	}

	// Sort newest first
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].Time.After(backups[j].Time)
	})

	return backups, nil
}

// isBackupArchiveFilename reports whether name is a backup archive Charon
// creates/manages: unencrypted (.zip) or age-encrypted (.zip.age). Used by
// ListBackups, CleanupOldBackups (via ListBackups), and GetLastBackupTime
// (via ListBackups) so encrypted backups are listed, pruned, and reflected
// in DB-health status identically to unencrypted ones (spec §3.2 — this was
// a real gap in v1, not just a docs correction).
func isBackupArchiveFilename(name string) bool {
	return strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".zip.age")
}

// randomFilenameSuffix returns a short random hex string appended to backup
// filenames so two backups created within the same wall-clock second (e.g. a
// manual backup immediately followed by RestoreBackupSafe's internal
// pre_restore safety snapshot, S1) never collide on the second-granularity
// timestamp and silently overwrite each other's archive on disk.
func randomFilenameSuffix() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// BackupOptions configures a single CreateBackupWithOptions call (spec §3.2).
type BackupOptions struct {
	// Type identifies why the backup is being created:
	// manual|scheduled|pre_restore|pre_delete|uploaded. Defaults to "manual" if empty.
	Type string
	// Encrypt requests age/scrypt passphrase encryption of the finished
	// archive (spec §3.6). Requires Passphrase to be non-empty.
	Encrypt bool
	// Passphrase is used only in memory for this call and is never logged
	// or persisted in plaintext (spec §3.6, §3.9).
	Passphrase string
	// UploadToRemote controls whether CreateBackupWithOptions fires the
	// remote-upload hook for this backup. nil means "default to the
	// pre-existing unconditional-upload behavior" (true) — preserves every
	// existing caller (manual jobs, RunScheduledBackup,
	// RestoreBackupSafe's S1 pre_restore step) unchanged without needing to
	// touch them (spec §12.2.2).
	UploadToRemote *bool
}

// resolveBackupPassphrase fills opts.Passphrase from the stored, encrypted
// backup.encryption_passphrase_enc setting when the caller requested
// encryption without supplying one explicitly (spec §12.2 — the Create
// dialog's "use the already-configured passphrase" default). Reuses the
// exact decrypt primitive backup_remote_service.go:335 already uses for
// stored target secrets. No-op (opts returned unmodified) when Encrypt is
// false, Passphrase is already non-empty, or no passphrase is stored —
// callers still get the existing "passphrase is required" error in that
// last case, from the unchanged check that already exists at the call
// site (backup_service.go:900, :679-681).
func (s *BackupService) resolveBackupPassphrase(opts BackupOptions) (BackupOptions, error) {
	if !opts.Encrypt || strings.TrimSpace(opts.Passphrase) != "" {
		return opts, nil
	}
	if s.db == nil || s.secrets == nil {
		return opts, nil
	}
	stored, ok := readBackupSettingString(s.db, SettingKeyBackupEncryptionPassphraseEnc)
	if !ok || strings.TrimSpace(stored) == "" {
		return opts, nil
	}
	// The passphrase setting has no key version column, so it is read untagged.
	plaintext, err := s.secrets.DecryptWithVersion(stored, 0)
	if err != nil {
		return opts, fmt.Errorf("decrypt stored backup passphrase: %w", err)
	}
	opts.Passphrase = string(plaintext)
	return opts, nil
}

// resolveAutomaticBackupOptions builds the BackupOptions for a backup Charon
// takes on its own (kind "scheduled" from cron, or "pre_delete" ahead of a
// certificate delete), applying the persisted encryption setting (spec §12.3)
// and leaving UploadToRemote unset so the remote-upload policy matches the
// scheduled path. Reuses resolveBackupPassphrase (§12.2.2) for the identical
// stored-passphrase decrypt path the manual-create flow now also uses.
func (s *BackupService) resolveAutomaticBackupOptions(kind string) (BackupOptions, error) {
	opts := BackupOptions{Type: kind}
	if s.db == nil {
		return opts, nil
	}
	opts.Encrypt = readBackupSettingBool(s.db, SettingKeyBackupEncryptionEnabled, false)
	if !opts.Encrypt {
		return opts, nil
	}
	return s.resolveBackupPassphrase(opts)
}

// CreateAutomaticBackup takes a backup Charon creates on its own behalf
// (kind is stored as the record Type, e.g. "pre_delete") and applies the same
// encryption and remote-upload resolution as RunScheduledBackup, so a safety
// backup never silently ignores the stored backup encryption setting. It
// returns the persisted record, or an error when the backup could not be
// created (including a stored-passphrase failure while encryption is on).
func (s *BackupService) CreateAutomaticBackup(kind string) (*models.BackupRecord, error) {
	opts, err := s.resolveAutomaticBackupOptions(kind)
	if err != nil {
		return nil, fmt.Errorf("resolve %s backup options: %w", kind, err)
	}
	record, err := s.CreateBackupWithOptions(opts)
	if err != nil {
		return nil, fmt.Errorf("create %s backup: %w", kind, err)
	}
	return record, nil
}

// CreateBackupWithOptions creates a format-v2 archive (charon.db + caddy/**
// + crowdsec/** + manifest.json written last, per spec §3.2), optionally
// encrypts it with age/scrypt (spec §3.6), persists a BackupRecord, and —
// once the local file is safely on disk — fires the remote-upload hook in a
// tracked goroutine (spec §3.7). Serialized against RestoreBackupSafe via mu
// so a create cannot race a restore touching the same DataDir (spec §3.10).
func (s *BackupService) CreateBackupWithOptions(opts BackupOptions) (*models.BackupRecord, error) {
	if opts.Type == "" {
		opts.Type = "manual"
	}

	if !s.mu.TryLock() {
		return nil, ErrBackupInProgress
	}
	record, err := s.createBackupLocked(opts)
	if err == nil {
		s.applyRetentionLocked(record.Filename)
	}
	s.mu.Unlock()

	if err != nil {
		return nil, err
	}

	s.fireRemoteUploadIfEnabled(opts, record)

	return record, nil
}

// fireRemoteUploadIfEnabled fires s.remoteUploadHook for record in a
// tracked goroutine, gated on opts.UploadToRemote (spec §12.2.2): nil or
// true fires (preserves the pre-existing unconditional-upload behavior for
// every caller that never sets the field — RunScheduledBackup and the
// synchronous create path), explicit false skips. Shared by
// CreateBackupWithOptions (the synchronous legacy/scheduled path, fired
// after s.mu.Unlock()) and runCreateBackupJob (the async manual-create job
// path — fired here instead, since that path never calls
// CreateBackupWithOptions and, even if it wanted to, cannot: it already
// holds s.mu via StartCreateBackupJob's deferred unlock, and
// CreateBackupWithOptions's own TryLock() would fail fast on the
// already-held, non-reentrant s.mu). The upload itself always runs in a
// new goroutine tracked by s.uploadWG, so calling this while s.mu is still
// held (the runCreateBackupJob case) is safe — the spawned goroutine never
// touches s.mu.
func (s *BackupService) fireRemoteUploadIfEnabled(opts BackupOptions, record *models.BackupRecord) {
	if s.remoteUploadHook == nil || record == nil {
		return
	}
	if opts.UploadToRemote != nil && !*opts.UploadToRemote {
		return
	}
	s.uploadWG.Add(1)
	go func() {
		defer s.uploadWG.Done()
		s.remoteUploadHook(s.uploadCtx, record)
	}()
}

// StartCreateBackupJob is the async entry point for POST /api/v1/backups
// (this plan's §3.2.1/§3.3.1). It runs the same fast, synchronous
// pre-checks CreateBackupWithOptions/createBackupLocked already perform
// (encrypt-without-passphrase, s.mu.TryLock()) — hoisted up so they still
// short-circuit before any BackupJob row is created — then creates the job
// row and spawns a tracked goroutine that runs the actual archive pipeline
// in the background, returning immediately (before that goroutine's work is
// done).
func (s *BackupService) StartCreateBackupJob(opts BackupOptions, audit RequestAuditInfo) (*models.BackupJob, error) {
	if opts.Type == "" {
		opts.Type = "manual"
	}
	if s.db == nil {
		return nil, fmt.Errorf("backup job tracking requires a database connection")
	}
	opts, err := s.resolveBackupPassphrase(opts)
	if err != nil {
		return nil, err
	}
	if opts.Encrypt && strings.TrimSpace(opts.Passphrase) == "" {
		return nil, fmt.Errorf("passphrase is required to encrypt backup")
	}

	if !s.mu.TryLock() {
		return nil, ErrBackupInProgress
	}

	now := time.Now()
	job := &models.BackupJob{
		Type:      "create",
		Status:    "pending",
		StartedAt: &now,
	}
	// Lock-leak fix (spec §3.3.1): TryLock() has already succeeded here,
	// but no goroutine exists yet to own s.mu.Unlock() — if persisting the
	// job row itself fails (disk full, GORM error), this function must
	// unlock synchronously before returning, since nothing else will.
	if err := s.db.Create(job).Error; err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("create backup job record: %w", err)
	}

	s.jobWG.Add(1)
	go func() {
		defer s.jobWG.Done()
		defer s.mu.Unlock()
		s.runCreateBackupJob(job, opts, audit)
	}()

	return job, nil
}

// runCreateBackupJob executes the create-backup pipeline for job in the
// background (called from the goroutine StartCreateBackupJob spawns, which
// owns s.mu for the duration via its own defer). Persists the job's
// progress (best-effort) and terminal outcome, and — for a permission-
// denied failure — a SecurityAudit row (spec §3.3.1's security-audit fix).
func (s *BackupService) runCreateBackupJob(job *models.BackupJob, opts BackupOptions, audit RequestAuditInfo) {
	s.markBackupJobRunning(job)
	progress := s.newBackupJobProgressFunc(job)

	record, err := s.createBackupLockedWithProgress(opts, progress)

	updates := map[string]interface{}{"finished_at": timePtr(time.Now())}
	if err != nil {
		logger.Log().WithError(err).WithField("job_uuid", job.UUID).Error("async backup job failed")
		updates["status"] = "failed"
		updates["error_message"] = err.Error()
		updates["error_code"] = backupErrorCode(err)
		// Security-audit fix (spec §3.3.1): respondPermissionError's
		// logPermissionAudit call is unreachable from this goroutine (no
		// gin.Context exists here) — restore the same audit trail using the
		// RequestAuditInfo the handler captured before this job started.
		s.auditBackupJobPermissionFailure("backup_create_failed", err, audit)
	} else {
		updates["status"] = "completed"
		updates["filename"] = record.Filename
		updates["result_uuid"] = record.UUID
		s.applyRetentionLocked(record.Filename)
		s.fireRemoteUploadIfEnabled(opts, record)
	}

	s.finishBackupJob(job, updates)
}

// markBackupJobRunning flips job's persisted Status from "pending" to
// "running" — best-effort, logged not fatal (spec §3.3.1: the job's
// in-memory struct returned to the synchronous caller stays "pending",
// matching §3.2.1's literal 202 response body; the goroutine advances it
// once actual work begins).
func (s *BackupService) markBackupJobRunning(job *models.BackupJob) {
	if updErr := s.db.Model(&models.BackupJob{}).Where("id = ?", job.ID).Update("status", "running").Error; updErr != nil {
		logger.Log().WithError(updErr).WithField("job_uuid", job.UUID).Warn("failed to mark backup job running")
	}
}

// newBackupJobProgressFunc returns the progress(stage) callback threaded
// into createBackupLockedWithProgress/restoreBackupSafeLockedWithProgress —
// a best-effort Stage column update at each pipeline checkpoint (spec
// §3.3.2), never fatal to the job on failure.
func (s *BackupService) newBackupJobProgressFunc(job *models.BackupJob) func(stage string) {
	return func(stage string) {
		if updErr := s.db.Model(&models.BackupJob{}).Where("id = ?", job.ID).Update("stage", stage).Error; updErr != nil {
			logger.Log().WithError(updErr).WithField("job_uuid", job.UUID).Warn("failed to update backup job stage")
		}
	}
}

// auditBackupJobPermissionFailure writes a SecurityAudit row for a
// permission-denied job failure (spec §3.3.1's security-audit fix) — a
// no-op unless err classifies via util.MapSaveErrorCode and a
// securityService is wired, mirroring logPermissionAudit's own guard.
func (s *BackupService) auditBackupJobPermissionFailure(action string, err error, audit RequestAuditInfo) {
	code, ok := util.MapSaveErrorCode(err)
	if !ok || s.securityService == nil {
		return
	}
	detailsJSON, _ := json.Marshal(map[string]any{"error_code": code, "admin": true, "path": s.BackupDir})
	if auditErr := s.securityService.LogAudit(&models.SecurityAudit{
		Actor:         audit.Actor,
		Action:        action,
		EventCategory: "permissions",
		Details:       string(detailsJSON),
		IPAddress:     audit.IPAddress,
		UserAgent:     audit.UserAgent,
	}); auditErr != nil {
		logger.Log().WithError(auditErr).Warn("failed to write security audit row for backup job failure")
	}
}

// finishBackupJob persists a job's terminal outcome (best-effort, logged
// not fatal — a failed status-column update must never crash the job
// goroutine).
func (s *BackupService) finishBackupJob(job *models.BackupJob, updates map[string]interface{}) {
	if updErr := s.db.Model(&models.BackupJob{}).Where("id = ?", job.ID).Updates(updates).Error; updErr != nil {
		logger.Log().WithError(updErr).WithField("job_uuid", job.UUID).Warn("failed to persist backup job outcome")
	}
}

// timePtr returns a pointer to t — a small helper so map literals (which
// cannot take the address of a composite literal field directly) can set
// BackupJob.FinishedAt/StartedAt (*time.Time) inline.
func timePtr(t time.Time) *time.Time {
	return &t
}

// backupErrorCode maps a CreateBackupWithOptions/RestoreBackupSafe sentinel
// error to the stable error_code string the frontend already keys UI copy
// off of (spec §3.10/§3.5). Falls back, in order, to (1)
// util.MapSaveErrorCode(err) — the same permission/readonly/locked
// classifier respondPermissionError already uses — so a permission-denied
// failure inside the job still gets its proper
// permissions_db_readonly/permissions_db_locked/permissions_write_denied
// code instead of ""; then (2) database.IsCorruptionError(err) to classify
// a raw VACUUM INTO error as "backup_database_corrupted" even if it wasn't
// caught by the pre-flight check (§3.9). Returns "" for a genuinely
// unclassified error.
func backupErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrInsufficientSpace):
		return "backup_insufficient_space"
	case errors.Is(err, ErrPassphraseRequired):
		return "backup_passphrase_required"
	case errors.Is(err, ErrPassphraseInvalid):
		return "backup_passphrase_invalid"
	case errors.Is(err, ErrNewerBackupFormat), errors.Is(err, ErrBackupValidationFailed):
		return "backup_validation_failed"
	case errors.Is(err, ErrRestoreUnrecoverable):
		return "backup_restore_unrecoverable"
	case errors.Is(err, ErrDatabaseCorrupted):
		return "backup_database_corrupted"
	}

	if code, ok := util.MapSaveErrorCode(err); ok {
		return code
	}
	if database.IsCorruptionError(err) {
		return "backup_database_corrupted"
	}
	return ""
}

// GetBackupJob looks up a BackupJob by its UUID (spec §3.2.3) —
// gorm.ErrRecordNotFound is returned untouched for the handler to map to a
// 404.
func (s *BackupService) GetBackupJob(jobUUID string) (*models.BackupJob, error) {
	var job models.BackupJob
	if err := s.db.Where("uuid = ?", jobUUID).First(&job).Error; err != nil {
		return nil, err
	}
	return &job, nil
}

// WaitForJobs blocks until every in-flight create/restore job goroutine has
// finished. Exported specifically for test determinism (mirrors how Stop()
// already awaits uploadWG) — not required by any production call site.
func (s *BackupService) WaitForJobs() {
	s.jobWG.Wait()
}

// reconcileStuckBackupJobs marks any BackupJob row left "running" or
// "pending" by a previous process (crashed/killed mid-job) as "failed" with
// a fixed ErrorMessage/ErrorCode, so a stale row is never polled forever.
// Mirrors reconcileStuckUploadingCopies (backup_remote_service.go) exactly;
// called once from NewBackupService, same place.
func reconcileStuckBackupJobs(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	now := time.Now()
	if err := db.Model(&models.BackupJob{}).
		Where("status IN ?", []string{"pending", "running"}).
		Updates(map[string]interface{}{
			"status":        "failed",
			"error_message": "process restarted while this job was in progress",
			"error_code":    "backup_job_interrupted",
			"finished_at":   &now,
		}).Error; err != nil {
		return fmt.Errorf("reconcile stuck backup jobs: %w", err)
	}
	return nil
}

// createBackupLocked is createBackupLockedWithProgress with no progress
// reporting — the pre-existing behavior every synchronous caller
// (CreateBackupWithOptions, RestoreBackupSafe's S1 step) continues to get
// unmodified (this plan's §3.3.1).
func (s *BackupService) createBackupLocked(opts BackupOptions) (*models.BackupRecord, error) {
	return s.createBackupLockedWithProgress(opts, nil)
}

// createBackupLockedWithProgress is createBackupLocked's body, with
// progress(stage) invoked at each checkpoint in this plan's §3.3.2 table
// (nil-safe: passing progress == nil, as createBackupLocked does, is a true
// no-op — every existing test for this pipeline is unaffected). Callers
// must already hold s.mu.
func (s *BackupService) createBackupLockedWithProgress(opts BackupOptions, progress func(stage string)) (*models.BackupRecord, error) {
	if opts.Encrypt && strings.TrimSpace(opts.Passphrase) == "" {
		return nil, fmt.Errorf("passphrase is required to encrypt backup")
	}

	dbPath := filepath.Join(s.DataDir, s.DatabaseName)
	dbInfo, statErr := os.Stat(dbPath)
	if os.IsNotExist(statErr) {
		return nil, fmt.Errorf("database file not found: %s", dbPath)
	}

	if dbInfo != nil {
		if spaceErr := s.checkSufficientSpaceLocked(dbInfo.Size()); spaceErr != nil {
			return nil, spaceErr
		}
	}

	if err := os.MkdirAll(s.BackupDir, 0o700); err != nil {
		return nil, fmt.Errorf("ensure backup directory: %w", err)
	}

	timestamp := time.Now().Format("2006-01-02_15-04-05")
	suffix, sfxErr := randomFilenameSuffix()
	if sfxErr != nil {
		return nil, fmt.Errorf("generate unique backup filename: %w", sfxErr)
	}
	baseFilename := fmt.Sprintf("backup_%s-%s.zip", timestamp, suffix)
	zipPath := filepath.Join(s.BackupDir, baseFilename)

	manifest := &BackupManifest{
		FormatVersion:         2,
		CreatedAt:             time.Now().UTC(),
		AppVersion:            version.Version,
		BackupType:            opts.Type,
		DatabaseName:          s.DatabaseName,
		EncryptionKeyRequired: s.computeEncryptionKeyRequired(),
	}

	// checking_integrity (NEW, this plan's §2.5/§3.9): a fast,
	// dedicated-connection PRAGMA quick_check pre-flight, before
	// writeV2Archive's VACUUM INTO snapshot is attempted, so a corrupted
	// live database fails fast with a clear, classifiable error instead of
	// however long VACUUM INTO takes to hit the same corruption on its own
	// (the original production log this plan investigates, §2.5).
	if progress != nil {
		progress("checking_integrity")
	}
	if err := checkDatabaseIntegrity(dbPath); err != nil {
		return nil, err
	}

	if progress != nil {
		progress("archiving_files")
	}
	if err := s.writeV2Archive(zipPath, dbPath, manifest); err != nil {
		_ = os.Remove(zipPath)
		return nil, err
	}

	finalPath := zipPath
	finalFilename := baseFilename
	encrypted := false

	if opts.Encrypt {
		if progress != nil {
			progress("encrypting")
		}
		encPath := zipPath + ".age"
		if err := encryptArchiveWithPassphrase(zipPath, encPath, opts.Passphrase); err != nil {
			_ = os.Remove(zipPath)
			_ = os.Remove(encPath)
			return nil, fmt.Errorf("encrypt backup archive: %w", err)
		}
		_ = os.Remove(zipPath)
		finalPath = encPath
		finalFilename = baseFilename + ".age"
		encrypted = true
	}

	if progress != nil {
		progress("computing_checksum")
	}
	sum, size, err := sha256File(finalPath)
	if err != nil {
		return nil, fmt.Errorf("checksum final backup archive: %w", err)
	}

	record := &models.BackupRecord{
		Filename:      finalFilename,
		Size:          size,
		SHA256:        sum,
		Type:          opts.Type,
		FormatVersion: 2,
		Encrypted:     encrypted,
		AppVersion:    version.Version,
		Status:        "completed",
	}

	if progress != nil {
		progress("finalizing")
	}
	if s.db != nil {
		if createErr := s.db.Create(record).Error; createErr != nil {
			logger.Log().WithError(createErr).WithField("filename", util.SanitizeForLog(finalFilename)).
				Warn("Failed to persist backup record")
		}
	}

	return record, nil
}

// checkSufficientSpaceLocked enforces the disk-full precheck (spec §3.10):
// available space in BackupDir must be at least 2x the current database
// size. Callers must hold s.mu.
func (s *BackupService) checkSufficientSpaceLocked(currentDBSize int64) error {
	available, err := s.GetAvailableSpace()
	if err != nil {
		// Best-effort: if we can't determine free space, don't block the
		// backup on it — GetAvailableSpace already covers the common
		// failure modes (missing dir, bad statfs) with its own error.
		logger.Log().WithError(err).Warn("Could not determine available disk space before backup; proceeding")
		return nil
	}

	needed := currentDBSize * 2
	if available < needed {
		return fmt.Errorf("%w: need at least %d bytes, have %d available", ErrInsufficientSpace, needed, available)
	}
	return nil
}

// writeV2Archive builds the format-v2 zip at zipPath: the SQLite snapshot of
// dbSourcePath, caddy/**, crowdsec/**, and finally manifest.json (spec
// §3.2 — manifest MUST be written last so every preceding entry's checksum
// is already known via the single-pass checksumWriter).
func (s *BackupService) writeV2Archive(zipPath, dbSourcePath string, manifest *BackupManifest) error {
	outFile, err := os.OpenFile(zipPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- Backup zip path controlled by app
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := outFile.Close(); closeErr != nil {
			logger.Log().WithError(closeErr).Warn("failed to close backup file")
		}
	}()

	w := zip.NewWriter(outFile)

	backupSourcePath, cleanupBackupSource, err := createSQLiteSnapshot(dbSourcePath)
	if err != nil {
		return fmt.Errorf("create sqlite snapshot before backup: %w", err)
	}
	defer cleanupBackupSource()

	if zipErr := s.addToZipTracked(w, backupSourcePath, s.DatabaseName, &manifest.Contents); zipErr != nil {
		return fmt.Errorf("backup db: %w", zipErr)
	}

	caddyDir := filepath.Join(s.DataDir, "caddy")
	if caddyErr := s.addDirToZipTracked(w, caddyDir, "caddy", &manifest.Contents); caddyErr != nil {
		// It's possible caddy dir doesn't exist yet, which is fine
		logger.Log().WithError(caddyErr).Warn("Warning: could not backup caddy dir")
	}

	if strings.TrimSpace(s.CrowdSecDir) != "" {
		if crowdsecErr := s.addDirToZipTracked(w, s.CrowdSecDir, "crowdsec", &manifest.Contents); crowdsecErr != nil {
			// Tolerate absence exactly like the caddy dir above (spec §3.2).
			logger.Log().WithError(crowdsecErr).Warn("Warning: could not backup crowdsec dir")
		}
	}

	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal backup manifest: %w", err)
	}

	manifestEntry, err := w.Create("manifest.json")
	if err != nil {
		return fmt.Errorf("create manifest entry: %w", err)
	}
	if _, err := manifestEntry.Write(manifestBytes); err != nil {
		return fmt.Errorf("write manifest entry: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("failed to finalize backup: %w", err)
	}

	return nil
}

// computeEncryptionKeyRequired reports whether any rows exist in tables
// whose columns are encrypted with CHARON_ENCRYPTION_KEY, so a restore-time
// warning can tell the operator that the target host needs the same key
// (spec §3.2, §3.6). A nil db (many unit tests, and any deployment without a
// live database wired into BackupService) is treated as "no" rather than an
// error — there is nothing to check.
func (s *BackupService) computeEncryptionKeyRequired() bool {
	if s.db == nil {
		return false
	}

	// The encrypted stores come from the one registry shared with rotation, so a
	// new encrypted column is covered here without a second list.
	for _, store := range crypto.EncryptedStores {
		if !s.db.Migrator().HasTable(store.Table) {
			// Partially migrated DB: not an error for this best-effort check.
			continue
		}
		has, err := store.HasRows(s.db)
		if err != nil {
			continue
		}
		if has {
			return true
		}
	}
	return false
}

// sha256File computes the SHA-256 checksum and size of the file at path
// without loading it fully into memory.
func sha256File(path string) (sum string, size int64, err error) {
	f, err := os.Open(path) // #nosec G304 -- path is a server-controlled backup archive path
	if err != nil {
		return "", 0, fmt.Errorf("open file for checksum: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	h := sha256.New()
	written, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("read file for checksum: %w", err)
	}

	return hex.EncodeToString(h.Sum(nil)), written, nil
}

// addToZip copies srcPath into the archive at zipPath without manifest
// checksum tracking. Kept for callers/tests that don't need a manifest
// (e.g. legacy in-place archive helpers) — CreateBackupWithOptions itself
// uses addToZipTracked so it can populate the v2 manifest in the same pass.
func (s *BackupService) addToZip(w *zip.Writer, srcPath, zipPath string) error {
	return s.addToZipTracked(w, srcPath, zipPath, nil)
}

// addToZipTracked copies srcPath into the zip archive at zipPath. If
// entries is non-nil, a ManifestEntry (streaming SHA-256 + size, via
// io.MultiWriter under the hood) is appended for this file — this is the
// single-pass checksum computation required by spec §3.2. Returns nil
// (graceful skip) when srcPath is absent, matching the historical addToZip
// behavior.
func (s *BackupService) addToZipTracked(w *zip.Writer, srcPath, zipPath string, entries *[]ManifestEntry) error {
	file, err := os.Open(srcPath) // #nosec G304 -- Source path controlled by app
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			logger.Log().WithError(closeErr).Warn("failed to close file after adding to zip")
		}
	}()

	f, err := w.Create(zipPath)
	if err != nil {
		return err
	}

	archivePath := filepath.ToSlash(zipPath)

	if entries == nil {
		if _, copyErr := io.Copy(f, file); copyErr != nil {
			return copyErr
		}
		return nil
	}

	cw := newChecksumWriter(f)
	if _, copyErr := io.Copy(cw, file); copyErr != nil {
		return copyErr
	}
	*entries = append(*entries, cw.Entry(archivePath))

	return nil
}

func (s *BackupService) addDirToZip(w *zip.Writer, srcDir, zipBase string) error {
	return s.addDirToZipTracked(w, srcDir, zipBase, nil)
}

// addDirToZipTracked walks srcDir, adding every regular file into the
// archive under zipBase, tracking manifest entries when entries is non-nil
// (see addToZipTracked).
func (s *BackupService) addDirToZipTracked(w *zip.Writer, srcDir, zipBase string, entries *[]ManifestEntry) error {
	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}

		zipPath := filepath.Join(zipBase, relPath)
		return s.addToZipTracked(w, path, zipPath, entries)
	})
}

// DeleteBackup removes a backup file
func (s *BackupService) DeleteBackup(filename string) error {
	cleanName := filepath.Base(filename)
	if filename != cleanName {
		return fmt.Errorf("invalid filename: path traversal attempt detected")
	}
	path := filepath.Join(s.BackupDir, cleanName)
	if !strings.HasPrefix(path, filepath.Clean(s.BackupDir)) {
		return fmt.Errorf("invalid filename: path traversal attempt detected")
	}
	return os.Remove(path)
}

// DeleteBackupAndRecords removes the archive filename from BackupDir and, when
// a database is attached, its BackupRecord and BackupRemoteCopy rows in one
// transaction. File-removal errors are returned unwrapped so callers can
// classify them with os.IsNotExist. Record cleanup is best-effort: a failure
// is logged and does not fail the call, since the archive is already gone.
func (s *BackupService) DeleteBackupAndRecords(filename string) error {
	if err := s.DeleteBackup(filename); err != nil {
		return err
	}
	if s.db == nil {
		return nil
	}

	var record models.BackupRecord
	if err := s.db.Where("filename = ?", filename).First(&record).Error; err != nil {
		return nil
	}
	// The copy rows and the record go together, so a failure leaves neither half behind.
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("backup_record_id = ?", record.ID).Delete(&models.BackupRemoteCopy{}).Error; err != nil {
			return fmt.Errorf("delete backup remote copy rows: %w", err)
		}
		if err := tx.Delete(&record).Error; err != nil {
			return fmt.Errorf("delete backup record: %w", err)
		}
		return nil
	})
	if err != nil {
		logger.Log().WithError(err).Warn("failed to delete backup record")
	}
	return nil
}

// GetBackupPath returns the full path to a backup file (for downloading)
func (s *BackupService) GetBackupPath(filename string) (string, error) {
	cleanName := filepath.Base(filename)
	if filename != cleanName {
		return "", fmt.Errorf("invalid filename: path traversal attempt detected")
	}
	path := filepath.Join(s.BackupDir, cleanName)
	if !strings.HasPrefix(path, filepath.Clean(s.BackupDir)) {
		return "", fmt.Errorf("invalid filename: path traversal attempt detected")
	}
	return path, nil
}

// rehydrateLiveDatabase reloads the currently-open SQLite database from the
// validated snapshot at sourcePath without requiring a process restart.
func (s *BackupService) rehydrateLiveDatabase(db *gorm.DB, sourcePath string) error {
	if db == nil {
		return fmt.Errorf("database handle is required")
	}

	// H1 defensive addition: ATTACH DATABASE is connection-scoped in
	// SQLite, and the transaction below must execute on that SAME
	// connection or restore_src.<table> becomes invisible ("no such
	// table"). Production already pins this via
	// internal/database/database.go's sqlDB.SetMaxOpenConns(1) on the
	// handle passed in here, but enforce it locally too so this function
	// is correct independent of how its caller wired the *gorm.DB —
	// idempotent/cheap if already 1.
	if sqlDB, sqlErr := db.DB(); sqlErr == nil {
		sqlDB.SetMaxOpenConns(1)
	}

	if _, err := os.Stat(sourcePath); err != nil {
		return fmt.Errorf("restored database file missing: %w", err)
	}

	tempRestoreFile, err := os.CreateTemp("", "charon-restore-src-*.sqlite")
	if err != nil {
		return fmt.Errorf("create temporary restore database copy: %w", err)
	}
	tempRestorePath := tempRestoreFile.Name()
	if closeErr := tempRestoreFile.Close(); closeErr != nil {
		_ = os.Remove(tempRestorePath)
		return fmt.Errorf("close temporary restore database file: %w", closeErr)
	}
	defer func() {
		_ = os.Remove(tempRestorePath)
	}()

	sourceFile, err := os.Open(sourcePath) // #nosec G304 -- sourcePath is the validated snapshot staged by the restore pipeline
	if err != nil {
		return fmt.Errorf("open restored database file: %w", err)
	}
	defer func() {
		_ = sourceFile.Close()
	}()

	destinationFile, err := os.OpenFile(tempRestorePath, os.O_WRONLY|os.O_TRUNC, 0o600) // #nosec G304 -- tempRestorePath is created by os.CreateTemp in this function
	if err != nil {
		return fmt.Errorf("open temporary restore database file: %w", err)
	}
	defer func() {
		_ = destinationFile.Close()
	}()

	if _, err := io.Copy(destinationFile, sourceFile); err != nil {
		return fmt.Errorf("copy restored database to temporary file: %w", err)
	}

	if err := destinationFile.Sync(); err != nil {
		return fmt.Errorf("sync temporary restore database file: %w", err)
	}

	// Enforcement is paused on one pinned connection for the whole swap, so the repair and the check see the same
	// session that copied the rows (see rehydrateOnConnection).
	return db.Connection(func(conn *gorm.DB) error {
		return s.rehydrateOnConnection(conn, tempRestorePath)
	})
}

// rehydrateOnConnection copies the restored tables into the live database on conn. It must run on the pinned
// connection: enforcement is paused there, the copy and the repair share its transaction, and enforcement is resumed
// on the same connection on every return path.
func (s *BackupService) rehydrateOnConnection(conn *gorm.DB, tempRestorePath string) error {
	if err := conn.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		return fmt.Errorf("disable foreign keys: %w", err)
	}
	// Enforcement goes back on through this connection on every return path, after the detach below.
	defer func() {
		if err := database.ResumeForeignKeys(conn); err != nil {
			logger.Log().WithError(err).Error("Could not turn database reference checks back on after the restore; the connection is replaced")
		}
	}()

	if err := conn.Exec("ATTACH DATABASE ? AS restore_src", tempRestorePath).Error; err != nil {
		logger.Log().WithError(err).Warn("failed to checkpoint restored sqlite wal before live rehydrate")
		return fmt.Errorf("attach restored database: %w", err)
	}

	detached := false
	defer func() {
		if !detached {
			err := conn.Exec("DETACH DATABASE restore_src").Error
			if err != nil {
				errMsg := strings.ToLower(err.Error())
				if !strings.Contains(errMsg, "locked") && !strings.Contains(errMsg, "busy") {
					logger.Log().WithError(err).Warn("failed to detach restore source database")
				}
			}
		}
	}()

	var currentTables []string
	// backup_jobs is deliberately excluded from the swap (discovered while
	// implementing this plan's §3.3.1 async-job commit, via its own
	// mandated TestStartRestoreJob_CompletesSuccessfully_DoesNotSelfDeadlock
	// regression test): every OTHER table here is genuine application
	// content that a restore is supposed to time-travel back to the
	// archive's snapshot, but backup_jobs is ephemeral bookkeeping for the
	// CURRENTLY RUNNING process's in-flight jobs — including this very
	// restore job. Without this exclusion, the DELETE FROM backup_jobs
	// below would wipe the row tracking this restore's own progress
	// (and the subsequent INSERT ... SELECT * FROM restore_src.backup_jobs
	// would only repopulate it with whatever stale rows existed when the
	// archive being restored was originally created — never this job),
	// so the terminal status update after this function returns would
	// silently affect zero rows and the frontend's poll for this exact
	// job_id would 404 right as the job finishes successfully.
	if err := conn.Raw(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name != 'backup_jobs'`).Scan(&currentTables).Error; err != nil {
		return fmt.Errorf("list current tables: %w", err)
	}

	restoredTableSet := map[string]struct{}{}
	var restoredTables []string
	if err := conn.Raw(`SELECT name FROM restore_src.sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&restoredTables).Error; err != nil {
		return fmt.Errorf("list restored tables: %w", err)
	}
	for _, tableName := range restoredTables {
		restoredTableSet[tableName] = struct{}{}
	}

	// H1 fix: the swap must be atomic. Previously each DELETE/INSERT ran as
	// its own autocommit statement; a mid-loop failure (constraint
	// violation, disk-full, interrupted connection) left tables 1..N-1
	// already on the NEW data, table N empty, and the rest still on OLD
	// data — a mixed state visible to every request against the live,
	// currently-serving *gorm.DB until the process restarts. Wrapping the
	// per-table loop and the sqlite_sequence handling in a single
	// transaction ensures a mid-loop failure rolls the live database back
	// to its exact pre-rehydrate state. ATTACH/DETACH DATABASE must stay
	// outside this transaction — SQLite disallows ATTACH/DETACH inside an
	// open transaction.
	var repairs []database.RepairResult
	if txErr := conn.Transaction(func(tx *gorm.DB) error {
		for _, tableName := range currentTables {
			quotedTable, err := quoteSQLiteIdentifier(tableName)
			if err != nil {
				return fmt.Errorf("quote table identifier: %w", err)
			}

			if err = tx.Exec("DELETE FROM " + quotedTable).Error; err != nil {
				return fmt.Errorf("clear table %s: %w", tableName, err)
			}

			if _, exists := restoredTableSet[tableName]; !exists {
				continue
			}

			columns, err := restoreCopyColumns(tx, tableName)
			if err != nil {
				return fmt.Errorf("copy table %s: %w", tableName, err)
			}
			columnList := strings.Join(columns, ", ")
			if err = tx.Exec("INSERT INTO " + quotedTable + " (" + columnList + ") SELECT " + columnList + " FROM restore_src." + quotedTable).Error; err != nil {
				return fmt.Errorf("copy table %s: %w", tableName, err)
			}
		}

		hasSQLiteSequence := false
		if err := tx.Raw(`SELECT COUNT(*) > 0 FROM restore_src.sqlite_master WHERE type='table' AND name='sqlite_sequence'`).Scan(&hasSQLiteSequence).Error; err != nil {
			return fmt.Errorf("check sqlite_sequence presence: %w", err)
		}

		if hasSQLiteSequence {
			if err := tx.Exec("DELETE FROM sqlite_sequence").Error; err != nil {
				return fmt.Errorf("clear sqlite_sequence: %w", err)
			}
			if err := tx.Exec("INSERT INTO sqlite_sequence (name, seq) SELECT name, seq FROM restore_src.sqlite_sequence").Error; err != nil {
				return fmt.Errorf("copy sqlite_sequence: %w", err)
			}
		}

		// Rows from the archive may break references the live schema declares; they are repaired inside the same
		// transaction, so a failed repair rolls the whole restore back.
		repaired, err := database.RepairReferences(tx)
		if err != nil {
			return fmt.Errorf("repair references after restore: %w", err)
		}
		repairs = repaired
		return nil
	}); txErr != nil {
		return txErr // rolled back atomically; live db is byte-for-byte its pre-rehydrate state
	}

	if err := conn.Exec("DETACH DATABASE restore_src").Error; err != nil {
		errMsg := strings.ToLower(err.Error())
		if !strings.Contains(errMsg, "locked") && !strings.Contains(errMsg, "busy") {
			return fmt.Errorf("detach restored database: %w", err)
		}
	} else {
		detached = true
	}

	// The restored file is detached and the rows are repaired and committed: check what remains, then enforcement is
	// resumed by the deferred call above.
	database.ReportReferenceCheck(conn, repairs)

	if err := conn.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error; err != nil {
		errMsg := strings.ToLower(err.Error())
		if !strings.Contains(errMsg, "locked") && !strings.Contains(errMsg, "busy") {
			return fmt.Errorf("checkpoint wal after rehydrate: %w", err)
		}
	}

	return nil
}

// Extraction hardening caps (spec §3.9/§3.10). These are package-level vars
// rather than consts so tests can shrink them to exercise the "exceeded"
// path without allocating multi-gigabyte fixtures; production code paths
// never mutate them.
var (
	// legacyPerEntryDecompressionCap is the flat per-entry decompression cap
	// used when no manifest-declared size is available for an entry (v1/
	// legacy archives, or any entry a v2 manifest doesn't mention). Raised
	// from v1's 100MB to 2GiB so a charon.db larger than 100MB (plausible
	// given RequestLog growth) is no longer permanently unrestorable.
	legacyPerEntryDecompressionCap int64 = 2 * 1024 * 1024 * 1024
	// manifestEntrySizeSlack is added on top of a v2 ManifestEntry's
	// checksum-verified declared Size to bound that entry's extraction, per
	// spec §3.5 V4 / §3.9.
	manifestEntrySizeSlack int64 = 64 * 1024
	// maxTotalExtractedSize bounds the sum of all bytes extracted from a
	// single archive, independent of any manifest, so a crafted manifest
	// cannot bypass it (spec §3.9).
	maxTotalExtractedSize int64 = 4 * 1024 * 1024 * 1024
	// maxExtractedEntryCount bounds the number of entries an archive may
	// contain, independent of any manifest (spec §3.9).
	maxExtractedEntryCount = 10000
)

// entryDecompressionCap returns the maximum number of bytes that may be
// decompressed for archive entry name. When sizes is non-nil and contains a
// checksum-verified declared size for name (v2 manifest path), the cap is
// that size plus manifestEntrySizeSlack; otherwise the flat legacy cap
// applies (v1/legacy archives, or entries a v2 manifest doesn't mention).
func entryDecompressionCap(name string, sizes map[string]int64) int64 {
	if sizes != nil {
		if declared, ok := sizes[name]; ok {
			return declared + manifestEntrySizeSlack
		}
	}
	return legacyPerEntryDecompressionCap
}

// extractDatabaseFromBackupWithSizes extracts the database (+ -wal/-shm
// siblings, if present) from zipPath to a temporary file. Entries named in
// sizes (archive-relative path -> checksum-verified declared size, from a v2
// manifest) get a per-entry cap scaled to that declared size + slack; nil
// sizes (a legacy archive without a manifest) uses the flat legacy cap for
// every entry (spec §3.5 V4-V5, §3.9).
func (s *BackupService) extractDatabaseFromBackupWithSizes(zipPath string, sizes map[string]int64) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("open backup archive: %w", err)
	}
	defer func() {
		_ = r.Close()
	}()

	var dbEntry *zip.File
	var walEntry *zip.File
	var shmEntry *zip.File
	for _, file := range r.File {
		switch filepath.Clean(file.Name) {
		case s.DatabaseName:
			dbEntry = file
		case s.DatabaseName + "-wal":
			walEntry = file
		case s.DatabaseName + "-shm":
			shmEntry = file
		}
	}

	if countErr := checkArchiveEntryCount(len(r.File)); countErr != nil {
		return "", countErr
	}
	if dbEntry == nil {
		return "", fmt.Errorf("database entry %s not found in backup archive", s.DatabaseName)
	}

	// The database and its -wal/-shm siblings share one budget for this pass.
	budget := newArchiveBudget()

	tmpFile, err := os.CreateTemp("", "charon-restore-db-*.sqlite")
	if err != nil {
		return "", fmt.Errorf("create restore snapshot file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close restore snapshot file: %w", err)
	}

	extractToPath := func(file *zip.File, destinationPath string) error {
		outFile, err := os.OpenFile(destinationPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- destinationPath is derived from controlled temp file paths
		if err != nil {
			return fmt.Errorf("open destination file: %w", err)
		}
		defer func() {
			_ = outFile.Close()
		}()

		rc, err := file.Open()
		if err != nil {
			return fmt.Errorf("open archive entry: %w", err)
		}
		defer func() {
			_ = rc.Close()
		}()

		entryCap := entryDecompressionCap(filepath.Clean(file.Name), sizes)
		if _, err := copyWithinBudget(outFile, rc, entryCap, budget); err != nil {
			if errors.Is(err, errEntryOverCap) {
				return fmt.Errorf("archive entry %s exceeded decompression limit (%d bytes), potential decompression bomb", file.Name, entryCap)
			}
			return fmt.Errorf("copy archive entry: %w", err)
		}
		if err := outFile.Sync(); err != nil {
			return fmt.Errorf("sync destination file: %w", err)
		}

		return nil
	}

	if err := extractToPath(dbEntry, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("extract database entry from backup archive: %w", err)
	}

	if walEntry != nil {
		walPath := tmpPath + "-wal"
		if err := extractToPath(walEntry, walPath); err != nil {
			_ = os.Remove(tmpPath)
			_ = os.Remove(walPath)
			return "", fmt.Errorf("extract wal entry from backup archive: %w", err)
		}

		if shmEntry != nil {
			shmPath := tmpPath + "-shm"
			if err := extractToPath(shmEntry, shmPath); err != nil {
				logger.Log().Warn("failed to extract sqlite shm entry from backup archive")
			}
		}

		if err := checkpointSQLiteDatabase(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			_ = os.Remove(walPath)
			_ = os.Remove(tmpPath + "-shm")
			return "", fmt.Errorf("checkpoint extracted sqlite wal: %w", err)
		}

		_ = os.Remove(walPath)
		_ = os.Remove(tmpPath + "-shm")
	}

	return tmpPath, nil
}

// unzipWithSkip extracts src into dest, skipping entries named in
// skipEntries, using the flat legacy per-entry decompression cap (no
// manifest available). RestoreBackupSafe's apply step uses
// unzipWithSkipManifest for the v2, manifest-scaled path; this entry point
// serves the F2 re-apply of the pre-restore archive.
func (s *BackupService) unzipWithSkip(src, dest string, skipEntries map[string]struct{}) error {
	return s.extractZip(src, dest, skipEntries, nil)
}

// unzipWithSkipManifest is unzipWithSkip, but entries named in sizes
// (archive-relative path -> checksum-verified declared size, from a v2
// manifest) get a per-entry cap scaled to that declared size + slack
// instead of the flat legacy cap (spec §3.5 A1, §3.9).
func (s *BackupService) unzipWithSkipManifest(src, dest string, skipEntries map[string]struct{}, sizes map[string]int64) error {
	return s.extractZip(src, dest, skipEntries, sizes)
}

// extractZip is the hardened extraction core shared by unzipWithSkip and
// unzipWithSkipManifest. Hardening applied (spec §3.9, v1 gaps):
//   - symlink entries (os.ModeSymlink) are rejected before extraction
//   - archive-supplied permission bits are ignored entirely: every
//     extracted regular file is forced to 0o600, every directory to 0o700
//   - per-entry decompression is bounded by entryDecompressionCap (scaled
//     to the manifest-declared size + slack for v2, flat legacy cap
//     otherwise)
//   - total extracted bytes across the whole archive is capped at
//     maxTotalExtractedSize, and entry count at maxExtractedEntryCount,
//     both independent of any manifest so a crafted manifest cannot bypass
//     them
func (s *BackupService) extractZip(src, dest string, skipEntries map[string]struct{}, sizes map[string]int64) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer func() {
		if err := r.Close(); err != nil {
			logger.Log().WithError(err).Warn("failed to close zip reader")
		}
	}()

	if err := checkArchiveEntryCount(len(r.File)); err != nil {
		return err
	}

	budget := newArchiveBudget()

	for _, f := range r.File {
		cleanName := filepath.Clean(f.Name)
		if skipEntries != nil {
			if _, skip := skipEntries[cleanName]; skip {
				continue
			}
		}

		// Reject symlink entries before extraction (v1 gap fix) — a
		// crafted archive must not be able to plant a symlink that later
		// extraction steps, or the running application, would follow.
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %s is a symlink, which is not allowed", f.Name)
		}

		// Use SafeJoinPath to prevent directory traversal attacks
		fpath, err := SafeJoinPath(dest, f.Name)
		if err != nil {
			return fmt.Errorf("invalid file path in archive: %w", err)
		}

		if f.FileInfo().IsDir() {
			// Use 0700 for extracted directories (private data workspace)
			_ = os.MkdirAll(fpath, 0o700)
			continue
		}

		// Use 0700 for parent directories
		if mkdirErr := os.MkdirAll(filepath.Dir(fpath), 0o700); mkdirErr != nil {
			return mkdirErr
		}

		// Archive-supplied permission bits are ignored entirely (v1 gap
		// fix) — a crafted/uploaded archive could otherwise claim
		// world-writable or setuid/setgid bits via f.Mode().
		outFile, err := os.OpenFile(fpath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // #nosec G304 -- File path from validated backup
		if err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			if closeErr := outFile.Close(); closeErr != nil {
				logger.Log().WithError(closeErr).Warn("failed to close temporary output file after f.Open() error")
			}
			return err
		}

		// The per-entry cap and the archive-wide budget both bound the copy, so
		// a run of just-under-cap entries cannot pass the total limit.
		entryCap := entryDecompressionCap(cleanName, sizes)
		_, err = copyWithinBudget(outFile, rc, entryCap, budget)
		if errors.Is(err, errEntryOverCap) {
			err = fmt.Errorf("file %s exceeded decompression limit (%d bytes), potential decompression bomb", f.Name, entryCap)
		}

		// Check for close errors on writable file
		if closeErr := outFile.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
		if closeErr := rc.Close(); closeErr != nil {
			logger.Log().WithError(closeErr).Warn("Failed to close reader")
		}

		if err != nil {
			return err
		}
	}
	return nil
}

// GetAvailableSpace returns the available disk space in bytes for the backup directory
func (s *BackupService) GetAvailableSpace() (int64, error) {
	return dbmaint.AvailableBytes(s.BackupDir)
}

// restoreFixup is a named data fix-up that runs after a live restore.
type restoreFixup struct {
	name string
	run  func(ctx context.Context, db *gorm.DB) error
}

// AddRestoreFixup registers a data fix-up for the restored tables. It runs after a live rehydrate, in registration
// order, after the encryption keys are re-registered and before the Caddy reload. A backup taken before the fix was
// written needs it again, so every fix-up must be idempotent. A failure is reported as a warning and the restore
// stands; the fix-up runs again at the next start.
func (s *BackupService) AddRestoreFixup(name string, fn func(ctx context.Context, db *gorm.DB) error) {
	s.restoreFixups = append(s.restoreFixups, restoreFixup{name: name, run: fn})
}
