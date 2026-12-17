package handlers

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
)

const (
	// EmergencyTokenEnvVar is the environment variable name for the emergency token
	EmergencyTokenEnvVar = "CHARON_EMERGENCY_TOKEN"

	// EmergencyTokenHeader is the HTTP header name for the emergency token
	EmergencyTokenHeader = "X-Emergency-Token"

	// MinTokenLength is the minimum required length for the emergency token
	MinTokenLength = 32
)

// EmergencyHandler handles emergency security reset operations
type EmergencyHandler struct {
	db              *gorm.DB
	securityService *services.SecurityService
	tokenService    *services.EmergencyTokenService
	caddyManager    CaddyConfigManager
	cerberus        CacheInvalidator
	managementNets  []*net.IPNet
	crowdsec        CrowdsecLifecycle
}

// NewEmergencyHandler creates a new EmergencyHandler
func NewEmergencyHandler(db *gorm.DB) *EmergencyHandler {
	return &EmergencyHandler{
		db:              db,
		securityService: services.NewSecurityService(db),
		tokenService:    services.NewEmergencyTokenService(db),
	}
}

// NewEmergencyHandlerWithDeps creates a new EmergencyHandler with optional cache invalidation and config reload.
func NewEmergencyHandlerWithDeps(db *gorm.DB, caddyManager CaddyConfigManager, cerberus CacheInvalidator) *EmergencyHandler {
	return &EmergencyHandler{
		db:              db,
		securityService: services.NewSecurityService(db),
		tokenService:    services.NewEmergencyTokenService(db),
		caddyManager:    caddyManager,
		cerberus:        cerberus,
	}
}

// NewEmergencyTokenHandler creates a handler for emergency token management endpoints
// This is an alias for NewEmergencyHandler, provided for semantic clarity in route registration
func NewEmergencyTokenHandler(tokenService *services.EmergencyTokenService) *EmergencyHandler {
	return &EmergencyHandler{
		db:              tokenService.DB(),
		securityService: nil, // Not needed for token management endpoints
		tokenService:    tokenService,
	}
}

// Close shuts down the handler's resources (e.g., SecurityService).
func (h *EmergencyHandler) Close() {
	if h.securityService != nil {
		h.securityService.Close()
	}
}

// SecurityReset disables all security modules for emergency lockout recovery.
// This endpoint works in conjunction with the EmergencyBypass middleware which
// validates the token and IP restrictions, then sets the emergency_bypass flag.
//
// Security measures:
// - EmergencyBypass middleware validates token and IP (timing-safe comparison)
// - All attempts (success and failure) are logged to audit trail with timestamp and IP
func (h *EmergencyHandler) SecurityReset(c *gin.Context) {
	clientIP := util.CanonicalizeIPForSecurity(c.ClientIP())
	startTime := time.Now()

	extendEmergencyReplyDeadline(c)

	// Check if request has been pre-validated by EmergencyBypass middleware
	if middleware.IsEmergencyBypass(c) {
		// Request already validated by middleware - proceed directly to reset
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_via_middleware",
		}).Debug("Emergency reset validated by middleware")

		// Proceed with security reset
		h.performSecurityReset(c, clientIP, startTime)
		return
	}

	// The direct path enforces the same management-network requirement as the
	// middleware before any token is evaluated.
	if !h.isManagementClient(clientIP) {
		h.logEnhancedAudit(clientIP, "emergency_reset_forbidden_source", "Request source outside management network", false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_forbidden_source",
		}).Warn("Emergency reset rejected: source outside management network")

		c.JSON(http.StatusForbidden, gin.H{
			"error":   "forbidden",
			"message": "Request source is not permitted.",
		})
		return
	}

	// Fallback: Legacy direct token validation (deprecated - use middleware)
	// This path is kept for backward compatibility but will be removed in future versions
	logger.Log().WithFields(logrus.Fields{
		"ip":     util.SanitizeForLog(clientIP),
		"action": "emergency_reset_legacy_path",
	}).Debug("Emergency reset using legacy direct validation")

	// Check if emergency token is configured
	configuredToken := os.Getenv(EmergencyTokenEnvVar)
	if configuredToken == "" {
		h.logEnhancedAudit(clientIP, "emergency_reset_not_configured", "Emergency token not configured", false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_not_configured",
		}).Warn("Emergency reset attempted but token not configured")

		c.JSON(http.StatusNotImplemented, gin.H{
			"error":   "not configured",
			"message": "Emergency reset is not configured. Set CHARON_EMERGENCY_TOKEN environment variable.",
		})
		return
	}

	// Validate token length
	if len(configuredToken) < MinTokenLength {
		h.logEnhancedAudit(clientIP, "emergency_reset_invalid_config", "Configured token too short", false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_invalid_config",
		}).Error("Emergency token configured but too short")

		c.JSON(http.StatusNotImplemented, gin.H{
			"error":   "not configured",
			"message": "Emergency token is configured but does not meet minimum length requirements.",
		})
		return
	}

	// Get token from header
	providedToken := c.GetHeader(EmergencyTokenHeader)
	if providedToken == "" {
		h.logEnhancedAudit(clientIP, "emergency_reset_missing_token", "No token provided in header", false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_missing_token",
		}).Warn("Emergency reset attempted without token")

		c.JSON(http.StatusUnauthorized, gin.H{
			"error":   "unauthorized",
			"message": "Emergency token required in X-Emergency-Token header.",
		})
		return
	}

	// Validate token using service (checks database first, then env var)
	_, err := h.tokenService.Validate(providedToken)
	if err != nil {
		h.logEnhancedAudit(clientIP, "emergency_reset_invalid_token", fmt.Sprintf("Token validation failed: %v", err), false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_invalid_token",
			"error":  util.SanitizeForLog(err.Error()),
		}).Warn("Emergency reset attempted with invalid token")

		c.JSON(http.StatusUnauthorized, gin.H{
			"error":   "unauthorized",
			"message": "Invalid or expired emergency token.",
		})
		return
	}

	// Token is valid - disable all security modules
	h.performSecurityReset(c, clientIP, startTime)
}

// errResetInterrupted is the reset result seen by StopAfterReset when the writes panic before they return.
var errResetInterrupted = errors.New("emergency reset did not complete")

// extendEmergencyReplyDeadline gives this request a write deadline of EmergencyResetReplyBudget, so the reply survives a
// slow apply even when the listening server has a shorter write timeout (GH #1757). Writers that cannot take a deadline
// (test recorders) keep their existing behaviour.
func extendEmergencyReplyDeadline(c *gin.Context) {
	if err := http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(EmergencyResetReplyBudget)); err != nil {
		logger.Log().WithError(err).Debug("Emergency reset could not extend the reply deadline")
	}
}

// performSecurityReset executes the actual security module disable operation. With the CrowdSec lifecycle wired, the
// writes run through ResetCrowdSecState and the engine stop is registered before that call, so it is released on
// every path, including a panic in the writes. The stop runs after the reply.
func (h *EmergencyHandler) performSecurityReset(c *gin.Context, clientIP string, startTime time.Time) {
	var disabledModules []string
	writes := func() error {
		var err error
		disabledModules, err = h.disableAllSecurityModules()
		return err
	}

	resetErr := errResetInterrupted
	if h.crowdsec == nil {
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_without_lifecycle",
		}).Warn("emergency reset ran without the CrowdSec lifecycle; the engine was not stopped")
		resetErr = writes()
	} else {
		defer func() { h.crowdsec.StopAfterReset(resetErr) }()
		resetErr = h.crowdsec.ResetCrowdSecState(writes)
	}

	if resetErr != nil {
		h.logEnhancedAudit(clientIP, "emergency_reset_failed", fmt.Sprintf("Failed to disable modules: %v", resetErr), false, time.Since(startTime))
		logger.Log().WithFields(logrus.Fields{
			"ip":     util.SanitizeForLog(clientIP),
			"action": "emergency_reset_failed",
			"error":  util.SanitizeForLog(resetErr.Error()),
		}).Error("Emergency reset failed to disable security modules")

		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "internal error",
			"message": "Failed to disable security modules. Check server logs.",
		})
		return
	}

	h.syncSecurityState(c.Request.Context())

	// Log successful reset
	h.logEnhancedAudit(clientIP, "emergency_reset_success", fmt.Sprintf("Disabled modules: %v", disabledModules), true, time.Since(startTime))
	logger.Log().WithFields(logrus.Fields{
		"ip":               util.SanitizeForLog(clientIP),
		"action":           "emergency_reset_success",
		"disabled_modules": disabledModules,
		"duration_ms":      time.Since(startTime).Milliseconds(),
	}).Warn("EMERGENCY SECURITY RESET: All security modules disabled")

	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"message":          "All security modules have been disabled. Please reconfigure security settings.",
		"disabled_modules": disabledModules,
	})
}

// securitySettingWrite is one setting that the emergency reset writes.
type securitySettingWrite struct {
	key   string
	value string
}

// emergencySecuritySettings lists the settings the reset disables, in write order. The Cerberus framework keys are
// not listed: the framework stays enabled so break glass testing keeps working.
var emergencySecuritySettings = []securitySettingWrite{
	{key: models.CrowdSecEnabledSettingKey, value: "false"},
	{key: "security.acl.enabled", value: "false"},
	{key: "security.waf.enabled", value: "false"},
	{key: "security.rate_limit.enabled", value: "false"},
}

// disableAllSecurityModules disables ACL, WAF, Rate Limit, and CrowdSec modules
// while keeping the Cerberus framework enabled for break glass testing.
func (h *EmergencyHandler) disableAllSecurityModules() ([]string, error) {
	disabledModules := []string{}

	// Disable each module via settings, in order. The CrowdSec keys come first, so a reset that fails part way has
	// already turned CrowdSec off whenever it has written anything, and the lifecycle can stop the engine on that basis.
	for _, s := range emergencySecuritySettings {
		setting := models.Setting{
			Key:      s.key,
			Value:    s.value,
			Category: "security",
			Type:     "bool",
		}

		if err := h.upsertSettingWithRetry(&setting); err != nil {
			return disabledModules, fmt.Errorf("failed to disable %s: %w", s.key, err)
		}
		disabledModules = append(disabledModules, s.key)
	}

	// Clear admin whitelist to prevent bypass persistence after reset
	adminWhitelistSetting := models.Setting{
		Key:      "security.admin_whitelist",
		Value:    "",
		Category: "security",
		Type:     "string",
	}
	if err := h.upsertSettingWithRetry(&adminWhitelistSetting); err != nil {
		return disabledModules, fmt.Errorf("failed to clear admin whitelist: %w", err)
	}

	// Clear the management access choice. The stored empty set (not an absent row) keeps the boot seed from
	// choosing lists again on the next start.
	clearedManagement, err := services.ManagementListsSetting([]string{})
	if err != nil {
		return disabledModules, fmt.Errorf("failed to clear the management access choice: %w", err)
	}
	if err := h.upsertSettingWithRetry(&clearedManagement); err != nil {
		return disabledModules, fmt.Errorf("failed to clear the management access choice: %w", err)
	}

	// Also update the SecurityConfig record if it exists
	if securityConfig, err := models.FindDefaultSecurityConfig(h.db); err == nil {
		securityConfig.Enabled = false
		securityConfig.AdminWhitelist = ""
		securityConfig.WAFMode = "disabled"
		securityConfig.RateLimitMode = "disabled"
		securityConfig.RateLimitEnable = false
		securityConfig.CrowdSecMode = "disabled"

		if err := h.db.Save(&securityConfig).Error; err != nil {
			logger.Log().WithError(err).Warn("Failed to update SecurityConfig record during emergency reset")
		}
	}

	if err := h.db.Where("action = ?", "block").Delete(&models.SecurityDecision{}).Error; err != nil {
		logger.Log().WithError(err).Warn("Failed to clear block security decisions during emergency reset")
	}

	return disabledModules, nil
}

func (h *EmergencyHandler) upsertSettingWithRetry(setting *models.Setting) error {
	const maxAttempts = 20

	_ = h.db.Exec("PRAGMA busy_timeout = 5000").Error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := h.db.Where(models.Setting{Key: setting.Key}).Assign(*setting).FirstOrCreate(setting).Error
		if err == nil {
			return nil
		}

		isTransientLock := isTransientSQLiteError(err)
		if isTransientLock && attempt < maxAttempts {
			wait := time.Duration(attempt) * 50 * time.Millisecond
			if wait > time.Second {
				wait = time.Second
			}
			time.Sleep(wait)
			continue
		}

		return err
	}

	return nil
}

func isTransientSQLiteError(err error) bool {
	if err == nil {
		return false
	}

	errMsg := strings.ToLower(err.Error())
	return strings.Contains(errMsg, "database is locked") ||
		strings.Contains(errMsg, "database table is locked") ||
		strings.Contains(errMsg, "database is busy") ||
		strings.Contains(errMsg, "busy") ||
		strings.Contains(errMsg, "locked")
}

// logAudit logs an emergency action to the security audit trail
func (h *EmergencyHandler) logAudit(actor, action, details string) {
	if h.securityService == nil {
		return
	}

	audit := &models.SecurityAudit{
		Actor:   actor,
		Action:  action,
		Details: details,
	}

	if err := h.securityService.LogAudit(audit); err != nil {
		logger.Log().WithError(err).Error("Failed to log emergency audit event")
	}
}

// logEnhancedAudit logs an emergency action with enhanced metadata (timestamp, result, duration)
func (h *EmergencyHandler) logEnhancedAudit(actor, action, details string, success bool, duration time.Duration) {
	if h.securityService == nil {
		return
	}

	result := "failure"
	if success {
		result = "success"
	}

	enhancedDetails := fmt.Sprintf("%s | result=%s | duration=%dms | timestamp=%s",
		details,
		result,
		duration.Milliseconds(),
		time.Now().UTC().Format(time.RFC3339))

	audit := &models.SecurityAudit{
		Actor:   actor,
		Action:  action,
		Details: enhancedDetails,
	}

	if err := h.securityService.LogAudit(audit); err != nil {
		logger.Log().WithError(err).Error("Failed to log emergency audit event")
	}
}

func (h *EmergencyHandler) syncSecurityState(ctx context.Context) {
	if h.cerberus != nil {
		h.cerberus.InvalidateCache()
	}
	if h.caddyManager == nil {
		return
	}

	if err := applyProxyConfigDetached(ctx, h.caddyManager, proxyApplyTimeout); err != nil {
		logger.Log().WithError(err).Warn("Failed to reload Caddy config after emergency reset")
	}
}

// GenerateToken generates a new emergency token with expiration policy
// POST /api/v1/emergency/token/generate
// Requires admin authentication
func (h *EmergencyHandler) GenerateToken(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// Get user ID from context
	var userIDPtr *uint
	if id, ok := middleware.CallerID(c); ok {
		userIDPtr = &id
	}

	// Parse request body
	type GenerateTokenRequest struct {
		ExpirationDays int `json:"expiration_days"` // 0 = never, 30/60/90 = preset, 1-365 = custom
	}

	var req GenerateTokenRequest
	if !bindJSON(c, &req) {
		return
	}

	// Validate expiration days
	if req.ExpirationDays < 0 || req.ExpirationDays > 365 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Expiration days must be between 0 and 365"})
		return
	}

	// Generate token
	response, err := h.tokenService.Generate(services.GenerateRequest{
		ExpirationDays: req.ExpirationDays,
		UserID:         userIDPtr,
	})
	if err != nil {
		logger.Log().WithError(err).Error("Failed to generate emergency token")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to generate token"})
		return
	}

	// Audit log
	clientIP := util.CanonicalizeIPForSecurity(c.ClientIP())
	h.logAudit(clientIP, "emergency_token_generated", fmt.Sprintf("Policy: %s, Expires: %v", response.ExpirationPolicy, response.ExpiresAt))

	c.JSON(http.StatusOK, response)
}

// GetTokenStatus returns token metadata (not the token itself)
// GET /api/v1/emergency/token/status
// Requires admin authentication
func (h *EmergencyHandler) GetTokenStatus(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	status, err := h.tokenService.GetStatus()
	if err != nil {
		logger.Log().WithError(err).Error("Failed to get token status")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to get token status"})
		return
	}

	c.JSON(http.StatusOK, status)
}

// RevokeToken revokes the current emergency token
// DELETE /api/v1/emergency/token
// Requires admin authentication
func (h *EmergencyHandler) RevokeToken(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	if err := h.tokenService.Revoke(); err != nil {
		logger.Log().WithError(err).Error("Failed to revoke emergency token")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Audit log
	clientIP := util.CanonicalizeIPForSecurity(c.ClientIP())
	h.logAudit(clientIP, "emergency_token_revoked", "Token revoked by admin")

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Emergency token revoked",
	})
}

// UpdateTokenExpiration updates the expiration policy for the current token
// PATCH /api/v1/emergency/token/expiration
// Requires admin authentication
func (h *EmergencyHandler) UpdateTokenExpiration(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// Parse request body
	type UpdateExpirationRequest struct {
		ExpirationDays int `json:"expiration_days"` // 0 = never, 30/60/90 = preset, 1-365 = custom
	}

	var req UpdateExpirationRequest
	if !bindJSON(c, &req) {
		return
	}

	// Validate expiration days
	if req.ExpirationDays < 0 || req.ExpirationDays > 365 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Expiration days must be between 0 and 365"})
		return
	}

	// Update expiration
	expiresAt, err := h.tokenService.UpdateExpiration(req.ExpirationDays)
	if err != nil {
		logger.Log().WithError(err).Error("Failed to update token expiration")
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// Audit log
	clientIP := util.CanonicalizeIPForSecurity(c.ClientIP())
	h.logAudit(clientIP, "emergency_token_expiration_updated", fmt.Sprintf("New expiration: %v", expiresAt))

	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"new_expires_at": expiresAt,
	})
}

// WithManagementCIDRs sets the networks allowed to use the direct reset path.
// An empty list selects the default private and loopback ranges. An invalid
// entry limits the networks to loopback; the error is reported once by
// middleware.EmergencyBypass at startup, so it is not logged again here.
func (h *EmergencyHandler) WithManagementCIDRs(cidrs []string) *EmergencyHandler {
	h.managementNets, _ = middleware.ParseManagementNets(cidrs)
	return h
}

// WithCrowdsecLifecycle wires the CrowdSec lifecycle that the emergency reset drives. A typed-nil handler is not wired.
func (h *EmergencyHandler) WithCrowdsecLifecycle(l CrowdsecLifecycle) *EmergencyHandler {
	h.crowdsec = LifecycleOrNil(l)
	return h
}

// isManagementClient reports whether the canonical client address is inside the
// management networks.
func (h *EmergencyHandler) isManagementClient(clientIP string) bool {
	nets := h.managementNets
	if nets == nil {
		nets, _ = middleware.ParseManagementNets(nil)
	}
	return middleware.IsManagementIP(nets, net.ParseIP(clientIP))
}
