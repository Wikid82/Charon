package services

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/gorm"
)

var (
	ErrSecurityConfigNotFound = errors.New("security config not found")
	ErrInvalidAdminCIDR       = errors.New("invalid admin whitelist CIDR")
	ErrBreakGlassInvalid      = errors.New("break-glass token invalid")
	// ErrAdminWhitelistMissing is returned when an enable has neither an allow-list nor a break-glass token.
	ErrAdminWhitelistMissing = errors.New("admin whitelist missing")
	// ErrAdminIPNotAllowed is returned when an enable comes from an address the allow-list does not hold.
	ErrAdminIPNotAllowed = errors.New("admin IP not present in admin_whitelist")
	// ErrSecurityConfigChanged is returned when the stored security config changed between the read that a
	// break-glass check was made against and the write; the caller retries with the current row.
	ErrSecurityConfigChanged = errors.New("security config changed; retry")
)

type SecurityService struct {
	db            *gorm.DB
	auditChan     chan *models.SecurityAudit
	done          chan struct{}  // Channel to signal goroutine to stop
	wg            sync.WaitGroup // WaitGroup to track goroutine completion
	closed        bool           // Flag to prevent double-close
	mu            sync.Mutex     // Mutex to protect closed flag
	pendingAudits atomic.Int64   // Audits accepted by LogAudit but not yet persisted
}

// NewSecurityService returns a SecurityService using the provided DB
func NewSecurityService(db *gorm.DB) *SecurityService {
	s := &SecurityService{
		db:        db,
		auditChan: make(chan *models.SecurityAudit, 100), // Buffered channel with capacity 100
		done:      make(chan struct{}),
	}
	// Start background goroutine to process audit events asynchronously
	s.wg.Add(1)
	go s.processAuditEvents()
	return s
}

// Close gracefully stops the SecurityService and waits for audit processing to complete
func (s *SecurityService) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return // Already closed
	}
	s.closed = true
	s.mu.Unlock()

	close(s.done)      // Signal the goroutine to stop
	close(s.auditChan) // Close the audit channel
	s.wg.Wait()        // Wait for the goroutine to finish
}

// Flush blocks until every audit accepted by LogAudit has been persisted
// (useful for testing). A generous deadline prevents hanging on a wedged
// database; channel length is not a reliable signal because an audit the
// worker has dequeued but not yet written is in neither the channel nor the DB.
func (s *SecurityService) Flush() {
	deadline := time.Now().Add(5 * time.Second)
	for s.pendingAudits.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
}

// Get returns the canonical singleton SecurityConfig row named "default".
// Rows under any other name are never returned: the proxy and Cerberus ignore them.
func (s *SecurityService) Get() (*models.SecurityConfig, error) {
	cfg, err := models.FindDefaultSecurityConfig(s.db)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSecurityConfigNotFound
		}
		return nil, err
	}
	return &cfg, nil
}

// GetByName returns the SecurityConfig row with the given name, or ErrSecurityConfigNotFound.
func (s *SecurityService) GetByName(name string) (*models.SecurityConfig, error) {
	var cfg models.SecurityConfig
	if err := s.db.Where("name = ?", name).First(&cfg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSecurityConfigNotFound
		}
		return nil, fmt.Errorf("find security config %q: %w", name, err)
	}
	return &cfg, nil
}

// UpsertSecurityConfig is Upsert on the given handle. A caller that writes inside its own write transaction passes that
// transaction, so the row save and the caller's other writes commit or roll back together.
func UpsertSecurityConfig(db *gorm.DB, cfg *models.SecurityConfig) error {
	if err := ValidateAdminWhitelist(cfg.AdminWhitelist); err != nil {
		return err
	}

	// If a breakglass token is present in BreakGlassHash as empty string,
	// do not overwrite it here. Token generation should be done explicitly.

	// Validate CrowdSec mode on input prior to any DB operations.
	if err := ValidateCrowdSecMode(cfg.CrowdSecMode); err != nil {
		return err
	}

	// Upsert behaviour: try to find existing record
	var existing models.SecurityConfig
	if err := db.Where("name = ?", cfg.Name).First(&existing).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// New record
			return db.Create(cfg).Error
		}
		return err
	}

	// Preserve existing BreakGlassHash if not provided
	if cfg.BreakGlassHash == "" {
		cfg.BreakGlassHash = existing.BreakGlassHash
	}
	existing.Enabled = cfg.Enabled
	existing.AdminWhitelist = cfg.AdminWhitelist
	// The CrowdSec mode is not copied: the CrowdSec lifecycle owns the stored value, so a save keeps it.
	existing.CrowdSecAPIURL = cfg.CrowdSecAPIURL
	existing.WAFRulesSource = cfg.WAFRulesSource
	existing.WAFLearning = cfg.WAFLearning
	existing.WAFParanoiaLevel = cfg.WAFParanoiaLevel
	existing.WAFExclusions = cfg.WAFExclusions
	existing.RateLimitBurst = cfg.RateLimitBurst
	existing.RateLimitRequests = cfg.RateLimitRequests
	existing.RateLimitWindowSec = cfg.RateLimitWindowSec
	existing.RateLimitBypassList = cfg.RateLimitBypassList

	return db.Save(&existing).Error
}

// GenerateBreakGlassToken generates a token, stores its bcrypt hash, and returns the plaintext token
func (s *SecurityService) GenerateBreakGlassToken(name string) (string, error) {
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", err
	}
	token := hex.EncodeToString(tokenBytes)

	hash, err := bcrypt.GenerateFromPassword([]byte(token), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}

	var cfg models.SecurityConfig
	if err := s.db.Where("name = ?", name).First(&cfg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			cfg = models.SecurityConfig{Name: name, BreakGlassHash: string(hash)}
			if createErr := s.db.Create(&cfg).Error; createErr != nil {
				return "", createErr
			}
			return token, nil
		}
		return "", err
	}

	cfg.BreakGlassHash = string(hash)
	if err := s.db.Save(&cfg).Error; err != nil {
		return "", err
	}
	return token, nil
}

// VerifyBreakGlassToken validates a provided token against the stored hash
func (s *SecurityService) VerifyBreakGlassToken(name, token string) (bool, error) {
	var cfg models.SecurityConfig
	if err := s.db.Where("name = ?", name).First(&cfg).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, ErrSecurityConfigNotFound
		}
		return false, err
	}
	if !BreakGlassTokenMatches(cfg.BreakGlassHash, token) {
		return false, ErrBreakGlassInvalid
	}
	return true, nil
}

// BreakGlassTokenMatches reports whether token matches the stored break-glass hash. It runs no query, so a caller inside a
// write transaction can use it on the row it has already read.
func BreakGlassTokenMatches(hash, token string) bool {
	return hash != "" && bcrypt.CompareHashAndPassword([]byte(hash), []byte(token)) == nil
}

// CheckCerberusEnableVerified is the allow-list or break-glass check a Cerberus enable must pass against the stored row.
// A break-glass code is matched by the caller before the write lock (bcrypt is slow), against hashSeen, the hash it
// read; tokenMatch is that result. Inside the lock the check refuses with ErrSecurityConfigChanged when the stored hash
// does not match hashSeen, so the match is only ever applied to the row it was computed for. Without a token the request
// IP must be on the admin allow-list, and an empty allow-list with no token refuses the enable. A row that does not
// exist yet (ID 0) has nothing to check.
func CheckCerberusEnableVerified(stored models.SecurityConfig, clientIP, token string, tokenMatch bool, hashSeen string) error {
	if stored.ID == 0 {
		return nil
	}
	if token != "" {
		if stored.BreakGlassHash != hashSeen {
			return ErrSecurityConfigChanged
		}
		if !tokenMatch {
			return ErrBreakGlassInvalid
		}
		return nil
	}
	if stored.AdminWhitelist == "" {
		return ErrAdminWhitelistMissing
	}
	if !adminWhitelistContains(stored.AdminWhitelist, clientIP) {
		return ErrAdminIPNotAllowed
	}
	return nil
}

// adminWhitelistContains reports whether ip is an entry of the comma-separated allow-list, either exactly or inside one
// of its CIDR ranges.
func adminWhitelistContains(whitelist, ip string) bool {
	for _, entry := range strings.Split(whitelist, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == ip {
			return true
		}
		if _, cidr, err := net.ParseCIDR(entry); err == nil && cidr.Contains(net.ParseIP(ip)) {
			return true
		}
	}
	return false
}

// LogDecision stores a security decision record
func (s *SecurityService) LogDecision(d *models.SecurityDecision) error {
	if d == nil {
		return nil
	}
	if d.UUID == "" {
		d.UUID = uuid.NewString()
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	return s.db.Create(d).Error
}

// ListDecisions returns recent security decisions, ordered by created_at desc
func (s *SecurityService) ListDecisions(limit int) ([]models.SecurityDecision, error) {
	var res []models.SecurityDecision
	q := s.db.Order("created_at desc")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&res).Error; err != nil {
		return nil, err
	}
	return res, nil
}

// LogAudit stores an audit entry asynchronously via buffered channel
func (s *SecurityService) LogAudit(a *models.SecurityAudit) error {
	if a == nil {
		return nil
	}
	if a.UUID == "" {
		a.UUID = uuid.NewString()
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now()
	}

	// Count before enqueueing so Flush never observes a gap between an
	// audit being accepted and the worker picking it up.
	s.pendingAudits.Add(1)

	if s.tryEnqueueAudit(a) {
		return nil
	}
	// The queue is full or the service is closed: persist on the caller's goroutine.
	defer s.pendingAudits.Add(-1)
	if err := s.persistAuditWithRetry(a); err != nil {
		return fmt.Errorf("persist audit synchronously: %w", err)
	}
	return nil
}

// tryEnqueueAudit makes a non-blocking send to the audit worker. It reports false when the queue is full or the
// service is closed. The lock keeps a send from racing Close, which closes auditChan; a send after Close would panic.
func (s *SecurityService) tryEnqueueAudit(a *models.SecurityAudit) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.auditChan <- a:
		return true
	default:
		return false
	}
}

func (s *SecurityService) persistAuditWithRetry(audit *models.SecurityAudit) error {
	const maxAttempts = 5
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := s.db.Create(audit).Error
		if err == nil {
			return nil
		}

		errMsg := strings.ToLower(err.Error())
		if strings.Contains(errMsg, "no such table") || strings.Contains(errMsg, "database is closed") {
			return nil
		}

		isTransientLock := strings.Contains(errMsg, "database is locked") || strings.Contains(errMsg, "database table is locked") || strings.Contains(errMsg, "busy")
		if isTransientLock && attempt < maxAttempts {
			time.Sleep(time.Duration(attempt) * 10 * time.Millisecond)
			continue
		}

		if isTransientLock {
			return nil
		}

		return err
	}

	return nil
}

// processAuditEvents processes audit events from the channel in the background
func (s *SecurityService) processAuditEvents() {
	defer s.wg.Done() // Mark goroutine as done when it exits

	for {
		select {
		case audit, ok := <-s.auditChan:
			if !ok {
				// Channel closed, exit goroutine
				return
			}
			s.handleAudit(audit)
		case <-s.done:
			// Service is shutting down - drain remaining audit events before exiting
			for audit := range s.auditChan {
				s.handleAudit(audit)
			}
			return
		}
	}
}

// handleAudit persists a dequeued audit and marks it no longer pending.
func (s *SecurityService) handleAudit(audit *models.SecurityAudit) {
	defer s.pendingAudits.Add(-1)
	if err := s.persistAuditWithRetry(audit); err != nil {
		// Silently ignore errors from closed databases (common in tests)
		// Only log for other types of errors
		errMsg := err.Error()
		if !strings.Contains(errMsg, "no such table") &&
			!strings.Contains(errMsg, "database is closed") {
			fmt.Printf("Failed to write audit log: %v\n", err)
		}
	}
}

// AuditLogFilter represents filtering criteria for audit log queries
type AuditLogFilter struct {
	Actor         string
	Action        string
	EventCategory string
	ResourceUUID  string
	StartDate     *time.Time
	EndDate       *time.Time
}

// actorFilterValues returns the stored actor values a filter should match.
// Entries written before the "user:<id>" format recorded the bare numeric ID,
// so a "user:<id>" filter also matches that legacy form.
func actorFilterValues(actor string) []string {
	if id, ok := strings.CutPrefix(actor, "user:"); ok && id != "" {
		if _, err := strconv.ParseUint(id, 10, 64); err == nil {
			return []string{actor, id}
		}
	}
	return []string{actor}
}

// ListAuditLogs retrieves audit logs with pagination and filtering
func (s *SecurityService) ListAuditLogs(filter AuditLogFilter, page, limit int) ([]models.SecurityAudit, int64, error) {
	var audits []models.SecurityAudit
	var total int64

	// Build query with filters
	query := s.db.Model(&models.SecurityAudit{})

	if filter.Actor != "" {
		query = query.Where("actor IN ?", actorFilterValues(filter.Actor))
	}
	if filter.Action != "" {
		query = query.Where("action = ?", filter.Action)
	}
	if filter.EventCategory != "" {
		query = query.Where("event_category = ?", filter.EventCategory)
	}
	if filter.ResourceUUID != "" {
		query = query.Where("resource_uuid = ?", filter.ResourceUUID)
	}
	if filter.StartDate != nil {
		query = query.Where("created_at >= ?", *filter.StartDate)
	}
	if filter.EndDate != nil {
		query = query.Where("created_at <= ?", *filter.EndDate)
	}

	// Get total count
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// Apply pagination
	offset := (page - 1) * limit
	if err := query.Order("created_at DESC").Offset(offset).Limit(limit).Find(&audits).Error; err != nil {
		return nil, 0, err
	}

	return audits, total, nil
}

// GetAuditLogByUUID retrieves a single audit log by its UUID
func (s *SecurityService) GetAuditLogByUUID(auditUUID string) (*models.SecurityAudit, error) {
	var audit models.SecurityAudit
	if err := s.db.Where("uuid = ?", auditUUID).First(&audit).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("audit log not found")
		}
		return nil, err
	}
	return &audit, nil
}

// ListAuditLogsByProvider retrieves audit logs for a specific DNS provider with pagination
func (s *SecurityService) ListAuditLogsByProvider(providerID uint, page, limit int) ([]models.SecurityAudit, int64, error) {
	var audits []models.SecurityAudit
	var total int64

	query := s.db.Model(&models.SecurityAudit{}).
		Where("event_category = ? AND resource_id = ?", "dns_provider", providerID)

	// Get total count
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	// Apply pagination
	offset := (page - 1) * limit
	if err := query.Order("created_at DESC").Offset(offset).Limit(limit).Find(&audits).Error; err != nil {
		return nil, 0, err
	}

	return audits, total, nil
}

// UpsertRuleSet saves or updates a ruleset content. See UpsertRuleSetAsSnapshot.
func (s *SecurityService) UpsertRuleSet(r *models.SecurityRuleSet) error {
	_, _, err := s.UpsertRuleSetAsSnapshot(r)
	return err
}

// UpsertRuleSetAsSnapshot saves or updates the rule set named r.Name and returns the stored row it replaced (before, nil
// on create) and the stored row it left (written). The name lookup and the write share one write-locked transaction.
// An update stamps last_updated with the save time.
func (s *SecurityService) UpsertRuleSetAsSnapshot(r *models.SecurityRuleSet) (before *models.SecurityRuleSet, written models.SecurityRuleSet, err error) {
	if r == nil {
		return nil, models.SecurityRuleSet{}, nil
	}
	// Basic validations
	if r.Name == "" {
		return nil, models.SecurityRuleSet{}, fmt.Errorf("rule set name required")
	}
	// Prevent huge payloads from being stored in DB (e.g., limit 2MB)
	if len(r.Content) > 2*1024*1024 {
		return nil, models.SecurityRuleSet{}, fmt.Errorf("ruleset content too large")
	}
	// A rule set without a rule line would load as a WAF that blocks nothing, so it is refused on create and update.
	if !models.HasRuleLines(r.Content) {
		return nil, models.SecurityRuleSet{}, ErrRuleSetEmpty
	}
	err = WithWriteLock(s.db, &models.SecurityRuleSet{}, func(tx *gorm.DB) error {
		var id uint
		var existing models.SecurityRuleSet
		findErr := tx.Where("name = ?", r.Name).First(&existing).Error
		switch {
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			if r.UUID == "" {
				r.UUID = uuid.NewString()
			}
			if r.LastUpdated.IsZero() {
				r.LastUpdated = time.Now()
			}
			if createErr := tx.Create(r).Error; createErr != nil {
				return createErr
			}
			id = r.ID
		case findErr != nil:
			return findErr
		default:
			prior := existing
			before = &prior
			existing.SourceURL = r.SourceURL
			existing.Content = r.Content
			existing.Mode = r.Mode
			existing.LastUpdated = time.Now()
			if saveErr := tx.Save(&existing).Error; saveErr != nil {
				return saveErr
			}
			id = existing.ID
		}
		stored, readErr := readRow[models.SecurityRuleSet](tx, id)
		if readErr != nil {
			return readErr
		}
		written = stored
		return nil
	})
	if err != nil {
		return nil, models.SecurityRuleSet{}, err
	}
	return before, written, nil
}

// RestoreRuleSet puts a refused save back: the replaced row is written back over the stored row (when before is set),
// or the created row is removed. A row changed since is kept (ErrRestoreSuperseded).
func (s *SecurityService) RestoreRuleSet(before *models.SecurityRuleSet, written models.SecurityRuleSet) error {
	if before == nil {
		return RemoveRowIfUnchanged(s.db, written.ID, written)
	}
	return RestoreRowIfUnchanged(s.db, before.ID, *before, written)
}

// ReinsertRuleSet puts a deleted rule set back with its original id. It is skipped, with ErrRestoreSuperseded, when a
// rule set with the same id, uuid or name exists again.
func (s *SecurityService) ReinsertRuleSet(before models.SecurityRuleSet) error {
	return ReinsertRow(s.db, fmt.Sprintf("rule set %d", before.ID), before, func(tx *gorm.DB, row *models.SecurityRuleSet) error {
		var taken int64
		if err := tx.Model(&models.SecurityRuleSet{}).
			Where("id = ? OR uuid = ? OR name = ?", row.ID, row.UUID, row.Name).
			Count(&taken).Error; err != nil {
			return fmt.Errorf("check rule set %d: %w", row.ID, err)
		}
		if taken > 0 {
			return fmt.Errorf("%w: the rule set exists again", ErrRestoreSuperseded)
		}
		return nil
	})
}

// ErrRuleSetInUse is returned when a rule set is the one the WAF uses: the default row's waf_rules_source names it.
var ErrRuleSetInUse = errors.New("rule set is the WAF rules source")

// ErrRuleSetEmpty is returned when a rule set's content has no rule line (SecRule, SecAction or Include).
var ErrRuleSetEmpty = errors.New("rule set has no rules")

// DeleteRuleSet removes a ruleset by id. See DeleteRuleSetAsSnapshot.
func (s *SecurityService) DeleteRuleSet(id uint) error {
	_, err := s.DeleteRuleSetAsSnapshot("id = ?", id)
	return err
}

// DeleteRuleSetByUUID removes a ruleset by its uuid. See DeleteRuleSetAsSnapshot.
func (s *SecurityService) DeleteRuleSetByUUID(ref string) error {
	_, err := s.DeleteRuleSetAsSnapshot("uuid = ?", ref)
	return err
}

// DeleteRuleSetAsSnapshot removes the ruleset matching query and returns the stored row it removed. The in-use check
// and the delete run in one write-locked transaction, so a config save that selects the rule set cannot interleave
// between them. A missing rule set returns gorm.ErrRecordNotFound (wrapped); a rule set in use returns ErrRuleSetInUse.
func (s *SecurityService) DeleteRuleSetAsSnapshot(query string, arg any) (models.SecurityRuleSet, error) {
	return DeleteRowAsSnapshot(s.db, query, arg, func(tx *gorm.DB, rs models.SecurityRuleSet) error {
		var inUse int64
		err := tx.Model(&models.SecurityConfig{}).
			Where("name = ? AND waf_rules_source = ?", models.DefaultSecurityConfigName, rs.Name).
			Count(&inUse).Error
		if err != nil {
			return fmt.Errorf("check rule set use: %w", err)
		}
		if inUse > 0 {
			return ErrRuleSetInUse
		}
		return nil
	})
}

// ListRuleSets returns all known rulesets
func (s *SecurityService) ListRuleSets() ([]models.SecurityRuleSet, error) {
	var res []models.SecurityRuleSet
	if err := s.db.Find(&res).Error; err != nil {
		return nil, err
	}
	return res, nil
}

// helper: reused from access_list_service validation for CIDR/IP parsing
func isValidCIDR(cidr string) bool {
	// Try parsing as single IP
	if ip := net.ParseIP(cidr); ip != nil {
		return true
	}
	// Try parsing as CIDR
	_, _, err := net.ParseCIDR(cidr)
	return err == nil
}
