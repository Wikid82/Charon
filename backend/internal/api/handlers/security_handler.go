package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/config"
	"github.com/Wikid82/charon/backend/internal/crowdsec"
	"github.com/Wikid82/charon/backend/internal/geoip"
	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
	"github.com/Wikid82/charon/backend/internal/services"
)

// WAFExclusionRequest represents a rule exclusion for false positives
type WAFExclusionRequest struct {
	RuleID      int    `json:"rule_id" binding:"required"`
	Target      string `json:"target,omitempty"`      // e.g., "ARGS:password"
	Description string `json:"description,omitempty"` // Human-readable reason
}

// WAFExclusion represents a stored rule exclusion
type WAFExclusion struct {
	RuleID      int    `json:"rule_id"`
	Target      string `json:"target,omitempty"`
	Description string `json:"description,omitempty"`
}

// CreateDecisionRequest is the client-facing DTO for manual decision creation.
// Enrichment fields (Scenario, Country, ExpiresAt) are system-populated and
// deliberately excluded to prevent clients from injecting arbitrary values.
type CreateDecisionRequest struct {
	IP      string `json:"ip" binding:"required"`
	Action  string `json:"action" binding:"required"`
	Host    string `json:"host,omitempty"`
	RuleID  string `json:"rule_id,omitempty"`
	Details string `json:"details,omitempty"`
}

// SecurityHandler handles security-related API requests.
type SecurityHandler struct {
	cfg          config.SecurityConfig
	db           *gorm.DB
	svc          *services.SecurityService
	caddyManager CaddyConfigManager
	geoipSvc     *services.GeoIPService
	geoipStore   *services.GeoIPDatabaseStore
	cerberus     CacheInvalidator
	crowdsec     CrowdsecLifecycle
	passwordGuard PasswordAttemptGuard
	// afterBreakGlassRead runs between the stored-row read and the locked write of an enable (tests only).
	afterBreakGlassRead func()
}

// SetPasswordAttemptGuard charges break-glass code checks to the sign-in budget.
func (h *SecurityHandler) SetPasswordAttemptGuard(g PasswordAttemptGuard) {
	h.passwordGuard = g
}

// WithCrowdsecLifecycle wires the CrowdSec lifecycle that the security switches drive. A typed-nil handler is not wired.
func (h *SecurityHandler) WithCrowdsecLifecycle(l CrowdsecLifecycle) *SecurityHandler {
	h.crowdsec = LifecycleOrNil(l)
	return h
}

// NewSecurityHandler creates a new SecurityHandler.
func NewSecurityHandler(cfg config.SecurityConfig, db *gorm.DB, caddyManager CaddyConfigManager) *SecurityHandler {
	svc := services.NewSecurityService(db)
	return &SecurityHandler{cfg: cfg, db: db, svc: svc, caddyManager: nilIfTypedNil(caddyManager)}
}

// NewSecurityHandlerWithDeps creates a new SecurityHandler with optional cache invalidation.
func NewSecurityHandlerWithDeps(cfg config.SecurityConfig, db *gorm.DB, caddyManager CaddyConfigManager, cerberus CacheInvalidator) *SecurityHandler {
	svc := services.NewSecurityService(db)
	return &SecurityHandler{cfg: cfg, db: db, svc: svc, caddyManager: nilIfTypedNil(caddyManager), cerberus: cerberus}
}

// Close stops the background audit goroutine. Required for test cleanup.
func (h *SecurityHandler) Close() {
	h.svc.Close()
}

// SetGeoIPService sets the GeoIP service for the handler and builds the database store over it. The store applies the
// proxy config after a change when the handler has a caddy manager.
func (h *SecurityHandler) SetGeoIPService(geoipSvc *services.GeoIPService) {
	h.geoipSvc = geoipSvc
	h.geoipStore = nil
	if geoipSvc == nil {
		return
	}
	var apply func(context.Context) error
	if mgr := h.caddyManager; mgr != nil {
		apply = func(ctx context.Context) error {
			return applyProxyConfigDetached(ctx, mgr, proxyApplyTimeout)
		}
	}
	h.geoipStore = services.NewGeoIPDatabaseStore(services.GeoIPDatabaseStoreConfig{
		Service:     geoipSvc,
		Apply:       apply,
		DataPath:    geoip.DataDatabasePath(),
		BundledPath: geoip.BundledDatabasePath(),
	})
}

// GetStatus returns the current status of all security services.
// Priority chain:
// 1. Settings table (highest - runtime overrides)
// 2. SecurityConfig DB record (middle - user configuration)
// 3. Static config (lowest - defaults)
func (h *SecurityHandler) GetStatus(c *gin.Context) {
	// Start with static config defaults
	enabled := h.cfg.CerberusEnabled
	wafMode := h.cfg.WAFMode
	rateLimitMode := h.cfg.RateLimitMode
	crowdSecMode := h.cfg.CrowdSecMode
	aclMode := h.cfg.ACLMode
	// The CrowdSec decision reads the default row, or the static mode when no row exists. This matches the proxy
	// config (caddy manager), so an empty row mode stays off instead of falling back to the static mode.
	crowdSecRow := models.SecurityConfig{CrowdSecMode: h.cfg.CrowdSecMode}
	// The default row for the module resolution; zero when no row exists, which has no opinion on any module.
	defaultRow := models.SecurityConfig{}

	// Override with database SecurityConfig if present (priority 2)
	if h.db != nil {
		if sc, err := models.FindDefaultSecurityConfig(h.db); err == nil {
			crowdSecRow = sc
			defaultRow = sc
			// SecurityConfig in DB takes precedence over static config
			enabled = sc.Enabled
			if sc.WAFMode != "" {
				wafMode = sc.WAFMode
			}
			if sc.RateLimitMode != "" {
				rateLimitMode = sc.RateLimitMode
			} else if sc.RateLimitEnable {
				rateLimitMode = "enabled"
			}
		}

		// Cerberus enabled override: the shared switch reading decides whenever a switch key is stored.
		if sw, err := models.ResolveCerberusSwitchKeys(h.db); err == nil && sw != models.CerberusSwitchAbsent {
			enabled = sw == models.CerberusSwitchOn
		}

		// CrowdSec: the enabled setting, then the row (same precedence as the proxy config).
		crowdSecOn, crowdSecErr := models.CrowdSecEnabled(h.db, crowdSecRow)
		if crowdSecErr != nil {
			logger.Log().WithError(crowdSecErr).Warn("Failed to read CrowdSec setting for status, using the default SecurityConfig row")
		}
		crowdSecMode = "disabled"
		if crowdSecOn {
			crowdSecMode = "local"
		}
	}

	// Map unknown/external mode to disabled
	if crowdSecMode != "local" && crowdSecMode != "disabled" {
		crowdSecMode = "disabled"
	}

	// WAF, rate limit and ACL: settings key, then the default row, then the static configuration (the proxy's order).
	// A decision that came from the settings key also sets the displayed mode.
	wafRes, wafErr := models.ResolveWAF(h.db, defaultRow, models.StaticWAFEnabled(h.cfg.WAFMode))
	logStatusReadError("waf", wafErr)
	if wafRes.FromSetting {
		wafMode = settingModeLabel(wafRes.Enabled)
		// An ON WAF keeps the stored block/monitor mode visible, so a settings key does not hide it.
		if stored := storedWAFActionMode(defaultRow.WAFMode); wafRes.Enabled && stored != "" {
			wafMode = stored
		}
	}
	rateLimitRes, rateLimitErr := models.ResolveRateLimit(h.db, defaultRow, h.cfg.RateLimitMode == "enabled")
	logStatusReadError("rate_limit", rateLimitErr)
	if rateLimitRes.FromSetting {
		rateLimitMode = settingModeLabel(rateLimitRes.Enabled)
	}
	aclRes, aclErr := models.ResolveACL(h.db, h.cfg.ACLMode == "enabled")
	logStatusReadError("acl", aclErr)
	if aclRes.FromSetting {
		aclMode = settingModeLabel(aclRes.Enabled)
	}

	// Compute effective enabled state for each feature
	wafEnabled := wafRes.Enabled
	rateLimitEnabled := rateLimitRes.Enabled
	crowdsecEnabled := crowdSecMode == "local"
	aclEnabled := aclRes.Enabled

	// All features require Cerberus to be enabled
	if !enabled {
		wafEnabled = false
		rateLimitEnabled = false
		crowdsecEnabled = false
		aclEnabled = false
		wafMode = "disabled"
		rateLimitMode = "disabled"
		crowdSecMode = "disabled"
		aclMode = "disabled"
	}

	wafStatus := gin.H{
		"mode":    wafMode,
		"enabled": wafEnabled,
	}
	rateLimitStatus := gin.H{
		"mode":    rateLimitMode,
		"enabled": rateLimitEnabled,
	}
	h.addAppliedState(wafStatus, rateLimitStatus, wafEnabled, rateLimitEnabled)
	aclStatus := gin.H{
		"mode":    aclMode,
		"enabled": aclEnabled,
	}
	h.addACLGeoIPReason(aclStatus, aclEnabled)

	response := gin.H{
		"cerberus": gin.H{"enabled": enabled},
		"crowdsec": gin.H{
			"mode":    crowdSecMode,
			"api_url": crowdsec.LocalLAPIURL,
			"enabled": crowdsecEnabled,
		},
		"waf":          wafStatus,
		"rate_limit":   rateLimitStatus,
		"acl":          aclStatus,
		"config_apply": latestConfigApplyState(h.db, isAdmin(c)),
	}
	if status, ok := h.upstreamNameChecksStatus(); ok {
		response["upstream_name_checks"] = status
	}
	c.JSON(http.StatusOK, response)
}

// settingModeLabel is the mode shown for a module whose settings key decided its state.
func settingModeLabel(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// storedWAFActionMode returns the lowercase, trimmed WAF mode from the default row when it is "block" or "monitor",
// or "" for any other value.
func storedWAFActionMode(rowMode string) string {
	mode := strings.ToLower(strings.TrimSpace(rowMode))
	if mode == "block" || mode == "monitor" {
		return mode
	}
	return ""
}

// logStatusReadError records a failed settings or row read behind the status response. The resolved state is still
// reported, using the default row or the static configuration.
func logStatusReadError(module string, err error) {
	if err == nil {
		return
	}
	logger.Log().WithError(err).WithField("module", module).Warn("Failed to read security module setting for status, using the default SecurityConfig row or static configuration")
}

// latestConfigApplyState reports the most recent proxy apply. The stored message is returned to administrators only,
// because it can quote configuration text. Other callers get the outcome without the message.
func latestConfigApplyState(db *gorm.DB, admin bool) gin.H {
	state := gin.H{
		"available": false,
		"status":    "unknown",
	}

	if db == nil {
		return state
	}

	var latest models.CaddyConfig
	err := db.Order("applied_at desc").First(&latest).Error
	if err != nil {
		return state
	}

	status := "failed"
	if latest.Success {
		status = "applied"
	}

	state["available"] = true
	state["status"] = status
	state["success"] = latest.Success
	state["applied_at"] = latest.AppliedAt
	if admin {
		state["error_msg"] = latest.ErrorMsg
	}

	return state
}

// securityConfigRedactedFields are the security config fields only administrators may read: the admin allow-list, the
// rate limit bypass list and the CrowdSec API address. Other callers receive the has_* flags in their place.
var securityConfigRedactedFields = []string{"admin_whitelist", "rate_limit_bypass_list", "crowdsec_api_url"}

// securityConfigFlags derives the response flags for a security config row.
func securityConfigFlags(cfg *models.SecurityConfig) map[string]any {
	return map[string]any{
		"has_admin_whitelist":        cfg.AdminWhitelist != "",
		"has_rate_limit_bypass_list": cfg.RateLimitBypassList != "",
	}
}

// ruleSetRedactedFields are the rule set fields only administrators may read: the rule text and the download address,
// which can carry credentials. Other callers receive has_content and content_line_count in their place.
var ruleSetRedactedFields = []string{"content", "source_url"}

// ruleSetFlags derives the response flags for a rule set.
func ruleSetFlags(rs models.SecurityRuleSet) map[string]any {
	return map[string]any{
		"has_content":        rs.Content != "",
		"content_line_count": countNonBlankLines(rs.Content),
	}
}

// countNonBlankLines counts the lines of content that hold anything besides whitespace.
func countNonBlankLines(content string) int {
	count := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

// GetConfig returns the site security configuration from DB or default
func (h *SecurityHandler) GetConfig(c *gin.Context) {
	cfg, err := h.svc.Get()
	if err != nil {
		if err == services.ErrSecurityConfigNotFound {
			c.JSON(http.StatusOK, gin.H{"config": nil})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read security config"})
		return
	}
	redacted, err := redactForRole(c, cfg, securityConfigRedactedFields, securityConfigFlags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"config": redacted})
}

// UpdateConfig creates or updates the SecurityConfig in DB
func (h *SecurityHandler) UpdateConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// Only the keys present in the body change; absent and null keys keep the stored value (see SecurityConfigUpdate).
	var update services.SecurityConfigUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	name := models.DefaultSecurityConfigName
	if update.Name != nil && *update.Name != "" {
		name = *update.Name
	}
	if update.AdminWhitelist != nil && refuseAdminAllowList(c, h.db, h.cfg.ACLMode, *update.AdminWhitelist) {
		return
	}
	saved, snapshot, err := h.svc.ApplyUpdate(auditActor(c), name, update)
	if err != nil {
		respondConfigUpdateError(c, err)
		return
	}
	// Apply updated config to Caddy so WAF mode changes take effect. A save the proxy refuses is rolled back, so the
	// stored config never holds a state Caddy rejected.
	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply security config changes to Caddy")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}
	if h.cerberus != nil {
		h.cerberus.InvalidateCache()
	}
	// Answer the stored row, so the response shows the stored CrowdSec mode and the row's UUID.
	c.JSON(http.StatusOK, gin.H{"config": saved})
}

// GenerateBreakGlass generates a break-glass token and returns the plaintext token once
func (h *SecurityHandler) GenerateBreakGlass(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	token, err := h.svc.GenerateBreakGlassToken(models.DefaultSecurityConfigName)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate break-glass token"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"token": token})
}

// ListDecisions returns recent security decisions
func (h *SecurityHandler) ListDecisions(c *gin.Context) {
	limit := 50
	if q := c.Query("limit"); q != "" {
		if v, err := strconv.Atoi(q); err == nil {
			limit = v
		}
	}
	list, err := h.svc.ListDecisions(limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list decisions"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"decisions": list})
}

// CreateDecision creates a manual decision (override) - for now no checks besides payload
func (h *SecurityHandler) CreateDecision(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req CreateDecisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	if req.IP == "" || req.Action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ip and action are required"})
		return
	}

	// CRITICAL: Validate IP format to prevent SQL injection via IP field
	// Must accept both single IPs and CIDR ranges
	if !isValidIP(req.IP) && !isValidCIDR(req.IP) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid IP address format"})
		return
	}

	// CRITICAL: Validate action enum
	// Only accept known action types to prevent injection via action field
	validActions := []string{"block", "allow", "captcha"}
	if !contains(validActions, req.Action) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid action"})
		return
	}

	// Map DTO to model — enrichment fields (Scenario, Country, ExpiresAt)
	// are intentionally excluded; they are system-populated only.
	payload := models.SecurityDecision{
		IP:      req.IP,
		Action:  req.Action,
		Host:    req.Host,
		RuleID:  req.RuleID,
		Details: sanitizeString(req.Details, 1000),
		Source:  "manual",
	}
	if err := h.svc.LogDecision(&payload); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to log decision"})
		return
	}
	// Record an audit entry
	actor := auditActor(c)
	_ = h.svc.LogAudit(&models.SecurityAudit{Actor: actor, Action: "create_decision", Details: payload.Details})
	c.JSON(http.StatusOK, gin.H{"decision": payload})
}

// ListRuleSets returns the list of known rulesets
func (h *SecurityHandler) ListRuleSets(c *gin.Context) {
	list, err := h.svc.ListRuleSets()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list rule sets"})
		return
	}
	body, err := redactListForRole(c, list, ruleSetRedactedFields, ruleSetFlags)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build response"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"rulesets": body})
}

// UpsertRuleSet uploads or updates a ruleset
func (h *SecurityHandler) UpsertRuleSet(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var payload models.SecurityRuleSet
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}
	if payload.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name required"})
		return
	}
	if err := h.svc.UpsertRuleSet(&payload); err != nil {
		if errors.Is(err, services.ErrRuleSetEmpty) {
			respondCoded(c, http.StatusBadRequest, codeRulesetEmpty, msgRulesetEmpty, nil)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to upsert ruleset"})
		return
	}
	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply rule set change to Caddy")
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}
	// Create an audit event
	actor := auditActor(c)
	_ = h.svc.LogAudit(&models.SecurityAudit{Actor: actor, Action: "upsert_ruleset", Details: payload.Name})
	c.JSON(http.StatusOK, gin.H{"ruleset": payload})
}

// DeleteRuleSet removes a ruleset by id
func (h *SecurityHandler) DeleteRuleSet(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// The path takes the ruleset uuid (the JSON id of a ruleset is hidden) or the numeric id.
	idParam := c.Param("id")
	if idParam == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id is required"})
		return
	}
	var deleteErr error
	if _, uuidErr := uuid.Parse(idParam); uuidErr == nil {
		deleteErr = h.svc.DeleteRuleSetByUUID(idParam)
	} else {
		id, parseErr := strconv.ParseUint(idParam, 10, 32)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
			return
		}
		deleteErr = h.svc.DeleteRuleSet(uint(id))
	}
	if deleteErr != nil {
		switch {
		case errors.Is(deleteErr, gorm.ErrRecordNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "ruleset not found"})
		case errors.Is(deleteErr, services.ErrRuleSetInUse):
			respondCoded(c, http.StatusConflict, codeWAFRulesetInUse, msgWAFRulesetInUse, nil)
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete ruleset"})
		}
		return
	}
	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply rule set change to Caddy")
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}
	actor := auditActor(c)
	_ = h.svc.LogAudit(&models.SecurityAudit{Actor: actor, Action: "delete_ruleset", Details: idParam})
	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// Enable turns Cerberus on. The allow-list or break-glass check runs against the row read under the write lock, and the
// enable is written in that same lock. A refused proxy apply restores the row.
func (h *SecurityHandler) Enable(c *gin.Context) {
	adminIP := c.ClientIP()
	var body struct {
		Token string `json:"break_glass_token"`
	}
	_ = c.ShouldBindJSON(&body)

	// A break-glass code is a password check. It draws on the sign-in budget and is matched before the write lock,
	// so the bcrypt comparison does not hold the lock; the locked check confirms the row was not replaced meanwhile.
	var hashSeen string
	tokenMatch := false
	if body.Token != "" {
		if !allowPasswordAttempt(h.passwordGuard, c) {
			return
		}
		stored, readErr := h.svc.Get()
		switch {
		case readErr == nil:
			hashSeen = stored.BreakGlassHash
		case errors.Is(readErr, services.ErrSecurityConfigNotFound):
			// No row yet: the locked check sees the same absence, or refuses if a row appeared.
		default:
			logger.Log().WithError(readErr).Error("Failed to read Cerberus config for enable")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read config"})
			return
		}
		tokenMatch = services.BreakGlassTokenMatches(hashSeen, body.Token)
	}
	if h.afterBreakGlassRead != nil {
		h.afterBreakGlassRead()
	}

	enabled := true
	_, snapshot, err := h.svc.ApplyUpdateFunc(auditActor(c), models.DefaultSecurityConfigName, func(stored models.SecurityConfig) (services.SecurityConfigUpdate, error) {
		if err := services.CheckCerberusEnableVerified(stored, adminIP, body.Token, tokenMatch, hashSeen); err != nil {
			return services.SecurityConfigUpdate{}, err
		}
		return services.SecurityConfigUpdate{Enabled: &enabled}, nil
	})
	switch {
	case errors.Is(err, services.ErrAdminWhitelistMissing):
		c.JSON(http.StatusBadRequest, gin.H{"error": "admin whitelist missing; provide break_glass_token or add admin_whitelist CIDR before enabling"})
		return
	case errors.Is(err, services.ErrBreakGlassInvalid):
		c.JSON(http.StatusUnauthorized, gin.H{"error": "break glass token invalid"})
		return
	case errors.Is(err, services.ErrSecurityConfigChanged):
		c.JSON(http.StatusConflict, gin.H{"error": "security configuration changed; retry", "error_code": "security_config_changed"})
		return
	case errors.Is(err, services.ErrAdminIPNotAllowed):
		c.JSON(http.StatusForbidden, gin.H{"error": "admin IP not present in admin_whitelist"})
		return
	case err != nil:
		logger.Log().WithError(err).Error("Failed to save Cerberus enable")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to enable Cerberus"})
		return
	}

	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply Cerberus enable to Caddy")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"enabled": true})
}

// Disable toggles Cerberus off; requires break-glass token or localhost request
func (h *SecurityHandler) Disable(c *gin.Context) {
	var body struct {
		Token string `json:"break_glass_token"`
	}
	_ = c.ShouldBindJSON(&body)
	// Allow requests from localhost to disable without token
	clientIP := c.ClientIP()
	if clientIP == "127.0.0.1" || clientIP == "::1" {
		h.persistDisabled(c)
		return
	}
	cfg, err := h.svc.Get()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read config"})
		return
	}
	if body.Token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "break glass token required to disable Cerberus from non-localhost"})
		return
	}
	if !allowPasswordAttempt(h.passwordGuard, c) {
		return
	}
	ok, err := h.svc.VerifyBreakGlassToken(cfg.Name, body.Token)
	if err != nil || !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "break glass token invalid"})
		return
	}
	h.persistDisabled(c)
}

// persistDisabled switches the default row and both Cerberus switch keys off in one write-locked transaction, then
// applies the proxy configuration. A failed apply restores the values the write changed, so the state a 500 leaves
// behind is the state before the request. It answers 500 when either step fails.
func (h *SecurityHandler) persistDisabled(c *gin.Context) {
	actor := auditActor(c)
	var snapshot models.ModuleStateSnapshot
	err := services.WithWriteLock(h.db, &models.Setting{}, func(tx *gorm.DB) error {
		row, err := models.ReadModuleRow(tx, models.DefaultSecurityConfigName)
		if err != nil {
			return err
		}
		if snapshot, err = models.CaptureModuleState(tx, models.DefaultSecurityConfigName, row); err != nil {
			return err
		}
		if err := writeModuleToggle(tx, models.CerberusFeatureSettingKey, false, actor); err != nil {
			return err
		}
		if row == nil {
			row = &models.SecurityConfig{Name: models.DefaultSecurityConfigName}
		}
		row.Enabled = false
		if err := services.UpsertSecurityConfig(tx, row); err != nil {
			return err
		}
		return snapshot.Seal(tx)
	})
	if err != nil {
		logger.Log().WithError(err).Error("Failed to disable Cerberus")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to disable Cerberus"})
		return
	}

	if h.cerberus != nil {
		h.cerberus.InvalidateCache()
	}

	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("Failed to reload Caddy config after Cerberus was disabled")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "saved, but applying the configuration failed"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"enabled": false})
}

// GetRateLimitPresets returns predefined rate limit configurations
func (h *SecurityHandler) GetRateLimitPresets(c *gin.Context) {
	presets := []map[string]any{
		{
			"id":          "standard",
			"name":        "Standard Web",
			"description": "Balanced protection for general web applications",
			"requests":    models.StandardRateLimitRequests,
			"window_sec":  models.StandardRateLimitWindowSec,
			"burst":       models.StandardRateLimitBurst,
		},
		{
			"id":          "api",
			"name":        "API Protection",
			"description": "Stricter limits for API endpoints",
			"requests":    30,
			"window_sec":  60,
			"burst":       10,
		},
		{
			"id":          "login",
			"name":        "Login Protection",
			"description": "Aggressive protection against brute-force",
			"requests":    5,
			"window_sec":  300,
			"burst":       2,
		},
		{
			"id":          "relaxed",
			"name":        "High Traffic",
			"description": "Higher limits for trusted, high-traffic apps",
			"requests":    500,
			"window_sec":  60,
			"burst":       100,
		},
	}
	c.JSON(http.StatusOK, gin.H{"presets": presets})
}

// GetWAFExclusions returns current WAF rule exclusions from SecurityConfig
func (h *SecurityHandler) GetWAFExclusions(c *gin.Context) {
	cfg, err := h.svc.Get()
	if err != nil {
		if err == services.ErrSecurityConfigNotFound {
			c.JSON(http.StatusOK, gin.H{"exclusions": []WAFExclusion{}})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read security config"})
		return
	}

	var exclusions []WAFExclusion
	if cfg.WAFExclusions != "" {
		if err := json.Unmarshal([]byte(cfg.WAFExclusions), &exclusions); err != nil {
			logger.Log().WithError(err).Warn("Failed to parse WAF exclusions")
			exclusions = []WAFExclusion{}
		}
	}

	c.JSON(http.StatusOK, gin.H{"exclusions": exclusions})
}

// errWAFExclusionsUnreadable is returned when the stored exclusion list is not valid JSON.
var errWAFExclusionsUnreadable = errors.New("stored WAF exclusions are not valid JSON")

// parseWAFExclusions decodes the stored exclusion list. An empty string holds no exclusions.
func parseWAFExclusions(raw string) ([]WAFExclusion, error) {
	var exclusions []WAFExclusion
	if raw == "" {
		return exclusions, nil
	}
	if err := json.Unmarshal([]byte(raw), &exclusions); err != nil {
		return nil, errWAFExclusionsUnreadable
	}
	return exclusions, nil
}

// wafExclusionsUpdate returns the update that stores exclusions as the JSON list.
func wafExclusionsUpdate(exclusions []WAFExclusion) (services.SecurityConfigUpdate, error) {
	raw, err := json.Marshal(exclusions)
	if err != nil {
		return services.SecurityConfigUpdate{}, fmt.Errorf("serialize WAF exclusions: %w", err)
	}
	stored := string(raw)
	return services.SecurityConfigUpdate{WAFExclusions: &stored}, nil
}

// AddWAFExclusion adds a rule exclusion to the WAF configuration. The duplicate check and the write share one write lock.
// A refused proxy apply restores the stored exclusions.
func (h *SecurityHandler) AddWAFExclusion(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req WAFExclusionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "rule_id is required"})
		return
	}

	if req.RuleID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "rule_id must be a positive integer"})
		return
	}

	newExclusion := WAFExclusion(req)
	_, snapshot, err := h.svc.ApplyUpdateFunc(auditActor(c), models.DefaultSecurityConfigName, func(stored models.SecurityConfig) (services.SecurityConfigUpdate, error) {
		exclusions, parseErr := parseWAFExclusions(stored.WAFExclusions)
		if parseErr != nil {
			logger.Log().WithError(parseErr).Warn("Failed to parse existing WAF exclusions")
			exclusions = []WAFExclusion{}
		}
		for _, e := range exclusions {
			if e.RuleID == req.RuleID && e.Target == req.Target {
				return services.SecurityConfigUpdate{}, services.ErrWAFExclusionExists
			}
		}
		return wafExclusionsUpdate(append(exclusions, newExclusion))
	})
	switch {
	case errors.Is(err, services.ErrWAFExclusionExists):
		c.JSON(http.StatusConflict, gin.H{"error": "exclusion for this rule_id and target already exists"})
		return
	case err != nil:
		logger.Log().WithError(err).Error("Failed to save WAF exclusion")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save exclusion"})
		return
	}

	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply WAF exclusion changes to Caddy")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}

	_ = h.svc.LogAudit(&models.SecurityAudit{
		Actor:   auditActor(c),
		Action:  "add_waf_exclusion",
		Details: strconv.Itoa(req.RuleID),
	})

	c.JSON(http.StatusOK, gin.H{"exclusion": newExclusion})
}

// DeleteWAFExclusion removes a rule exclusion by rule_id. The lookup and the write share one write lock. A refused proxy
// apply restores the stored exclusions.
func (h *SecurityHandler) DeleteWAFExclusion(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	ruleIDParam := c.Param("rule_id")
	if ruleIDParam == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "rule_id is required"})
		return
	}

	ruleID, err := strconv.Atoi(ruleIDParam)
	if err != nil || ruleID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid rule_id"})
		return
	}

	// Get optional target query parameter (for exclusions with specific targets)
	target := c.Query("target")

	_, snapshot, err := h.svc.ApplyUpdateFunc(auditActor(c), models.DefaultSecurityConfigName, func(stored models.SecurityConfig) (services.SecurityConfigUpdate, error) {
		exclusions, parseErr := parseWAFExclusions(stored.WAFExclusions)
		if parseErr != nil {
			return services.SecurityConfigUpdate{}, parseErr
		}
		// Match by rule_id and target (empty target matches exclusions without target)
		kept := make([]WAFExclusion, 0, len(exclusions))
		found := false
		for _, e := range exclusions {
			if e.RuleID == ruleID && e.Target == target {
				found = true
				continue
			}
			kept = append(kept, e)
		}
		if !found {
			return services.SecurityConfigUpdate{}, services.ErrWAFExclusionNotFound
		}
		return wafExclusionsUpdate(kept)
	})
	switch {
	case errors.Is(err, services.ErrWAFExclusionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "exclusion not found"})
		return
	case errors.Is(err, errWAFExclusionsUnreadable):
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to parse exclusions"})
		return
	case err != nil:
		logger.Log().WithError(err).Error("Failed to save WAF exclusions")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save exclusions"})
		return
	}

	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("failed to apply WAF exclusion changes to Caddy")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}

	_ = h.svc.LogAudit(&models.SecurityAudit{
		Actor:   auditActor(c),
		Action:  "delete_waf_exclusion",
		Details: ruleIDParam,
	})

	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// isValidIP validates that s is a valid IPv4 or IPv6 address
func isValidIP(s string) bool {
	return net.ParseIP(s) != nil
}

// isValidCIDR validates that s is a valid CIDR notation
func isValidCIDR(s string) bool {
	_, _, err := net.ParseCIDR(s)
	return err == nil
}

// contains checks if a string exists in a slice
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

// sanitizeString removes control characters and enforces max length
func sanitizeString(s string, maxLen int) string {
	// Remove null bytes and other control characters
	s = strings.Map(func(r rune) rune {
		if r == 0 || (r < 32 && r != '\n' && r != '\r' && r != '\t') {
			return -1 // Remove character
		}
		return r
	}, s)

	// Enforce max length
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

// Security module enable/disable endpoints (Phase 2)
// These endpoints allow granular control over individual security modules

// EnableACL enables the  Access Control List security module
// POST /api/v1/security/acl/enable
func (h *SecurityHandler) EnableACL(c *gin.Context) {
	h.toggleSecurityModule(c, "security.acl.enabled", true)
}

// DisableACL disables the Access Control List security module
// POST /api/v1/security/acl/disable
func (h *SecurityHandler) DisableACL(c *gin.Context) {
	h.toggleSecurityModule(c, "security.acl.enabled", false)
}

// PatchACL handles PATCH requests to enable/disable ACL based on JSON body
// PATCH /api/v1/security/acl
// Expects: {"enabled": true/false}
func (h *SecurityHandler) PatchACL(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	h.toggleSecurityModule(c, "security.acl.enabled", req.Enabled)
}

// EnableWAF enables the Web Application Firewall security module
// POST /api/v1/security/waf/enable
func (h *SecurityHandler) EnableWAF(c *gin.Context) {
	h.toggleSecurityModule(c, "security.waf.enabled", true)
}

// DisableWAF disables the Web Application Firewall security module
// POST /api/v1/security/waf/disable
func (h *SecurityHandler) DisableWAF(c *gin.Context) {
	h.toggleSecurityModule(c, "security.waf.enabled", false)
}

// PatchWAF handles PATCH requests to enable/disable WAF based on JSON body
// PATCH /api/v1/security/waf
// Expects: {"enabled": true/false}
func (h *SecurityHandler) PatchWAF(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	h.toggleSecurityModule(c, "security.waf.enabled", req.Enabled)
}

// EnableCerberus enables the Cerberus security monitoring module
// POST /api/v1/security/cerberus/enable
func (h *SecurityHandler) EnableCerberus(c *gin.Context) {
	h.toggleSecurityModule(c, "feature.cerberus.enabled", true)
}

// DisableCerberus disables the Cerberus security monitoring module
// POST /api/v1/security/cerberus/disable
func (h *SecurityHandler) DisableCerberus(c *gin.Context) {
	h.toggleSecurityModule(c, "feature.cerberus.enabled", false)
}

// EnableCrowdSec starts the CrowdSec engine through the lifecycle, which also turns the CrowdSec setting on.
// POST /api/v1/security/crowdsec/enable
func (h *SecurityHandler) EnableCrowdSec(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	h.switchCrowdSec(c, true)
}

// DisableCrowdSec stops the CrowdSec engine through the lifecycle, which also turns the CrowdSec setting off.
// POST /api/v1/security/crowdsec/disable
func (h *SecurityHandler) DisableCrowdSec(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	h.switchCrowdSec(c, false)
}

// PatchCrowdSec starts or stops the CrowdSec engine through the lifecycle, based on the JSON body.
// PATCH /api/v1/security/crowdsec
// Expects: {"enabled": true/false}
func (h *SecurityHandler) PatchCrowdSec(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	h.switchCrowdSec(c, req.Enabled)
}

// switchCrowdSec drives the CrowdSec engine for an admin caller and answers with the switch result. The handler
// writes nothing itself: the lifecycle owns the setting, the mode and the proxy configuration. The 200 body keeps the
// module keys and adds the engine fields; lapi_ready is only reported on enable.
func (h *SecurityHandler) switchCrowdSec(c *gin.Context, enabled bool) {
	if h.crowdsec == nil {
		respondCoded(c, http.StatusServiceUnavailable, codeCrowdsecUnavailable, msgCrowdsecUnavailable, nil)
		return
	}

	body := gin.H{
		"success": true,
		"module":  models.CrowdSecEnabledSettingKey,
		"enabled": enabled,
	}
	if enabled {
		res, err := h.crowdsec.StartCrowdSec(c.Request.Context())
		if err != nil {
			respondCrowdsecLifecycleError(c, err)
			return
		}
		body["applied"] = res.ProxyApplied
		body["status"] = res.Status
		body["lapi_ready"] = res.LAPIReady
	} else {
		res, err := h.crowdsec.StopCrowdSec(c.Request.Context())
		if err != nil {
			respondCrowdsecLifecycleError(c, err)
			return
		}
		body["applied"] = res.ProxyApplied
		body["status"] = "stopped"
	}

	c.JSON(http.StatusOK, body)
}

// EnableRateLimit enables the Rate Limiting security module
// POST /api/v1/security/rate-limit/enable
func (h *SecurityHandler) EnableRateLimit(c *gin.Context) {
	h.toggleSecurityModule(c, "security.rate_limit.enabled", true)
}

// DisableRateLimit disables the Rate Limiting security module
// POST /api/v1/security/rate-limit/disable
func (h *SecurityHandler) DisableRateLimit(c *gin.Context) {
	h.toggleSecurityModule(c, "security.rate_limit.enabled", false)
}

// PatchRateLimit handles PATCH requests to enable/disable Rate Limiting based on JSON body
// PATCH /api/v1/security/rate-limit
// Expects: {"enabled": true/false}
func (h *SecurityHandler) PatchRateLimit(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	h.toggleSecurityModule(c, "security.rate_limit.enabled", req.Enabled)
}

// toggleSecurityModule switches one module on or off. The write and the Cerberus cache drop run under the shared write
// lock; when the proxy apply fails, the pre-image of the module keys and the default row is restored and the request
// answers 500.
func (h *SecurityHandler) toggleSecurityModule(c *gin.Context, settingKey string, enabled bool) {
	if !requireAdmin(c) {
		return
	}

	if settingKey == models.SecurityACLEnabledSettingKey && enabled && !allowACLEnable(c, newManagementGuard(h.db, h.cfg.ACLMode)) {
		return
	}

	actor := auditActor(c)
	var snapshot models.ModuleStateSnapshot
	err := services.WithWriteLock(h.db, &models.Setting{}, func(tx *gorm.DB) error {
		row, err := models.ReadModuleRow(tx, models.DefaultSecurityConfigName)
		if err != nil {
			return err
		}
		if snapshot, err = models.CaptureModuleState(tx, models.DefaultSecurityConfigName, row, settingKey); err != nil {
			return err
		}
		if err := writeModuleToggle(tx, settingKey, enabled, actor); err != nil {
			return err
		}
		return snapshot.Seal(tx)
	})
	if err != nil {
		logger.Log().WithError(err).Errorf("Failed to update security module setting %s", settingKey)
		c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleWriteFailed})
		return
	}

	if h.cerberus != nil {
		h.cerberus.InvalidateCache()
	}

	if h.caddyManager != nil {
		if err := applyProxyConfigDetached(c.Request.Context(), h.caddyManager, proxyApplyTimeout); err != nil {
			logger.Log().WithError(err).Warn("Failed to reload Caddy config after security module toggle")
			restoreModuleState(h.db, h.cerberus, snapshot)
			c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
			return
		}
	}

	logger.Log().Info("Security module toggled")

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"module":  settingKey,
		"enabled": enabled,
		"applied": true,
	})
}

// upsertSetting writes the setting's value and metadata, creating the row when it is missing.
func upsertSetting(db *gorm.DB, setting models.Setting) error {
	if err := db.Where(models.Setting{Key: setting.Key}).Assign(setting).FirstOrCreate(&setting).Error; err != nil {
		return fmt.Errorf("save setting %s: %w", setting.Key, err)
	}

	return nil
}

// allowACLEnable is a lock-out guard, not authorisation: it stops the ACL from being turned on in a state that would
// refuse the calling administrator from Charon's own interface. It does not decide who may change security settings
// (that is requireAdmin). The stored management choice is judged with the ACL on.
func allowACLEnable(c *gin.Context, guard managementGuard) bool {
	st, err := guard.current(callerAddress(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check management access"})
		return false
	}
	st.aclOn = true
	return !guard.refuses(c, st)
}
