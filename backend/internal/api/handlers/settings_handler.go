package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/security"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/utils"
)

// CaddyConfigManager interface for triggering Caddy config reload
type CaddyConfigManager interface {
	ApplyConfig(ctx context.Context) error
}

// CacheInvalidator interface for invalidating security settings cache
type CacheInvalidator interface {
	InvalidateCache()
}

// BrowserOriginRefresher rebuilds the cross-origin check after the public address setting changes.
type BrowserOriginRefresher interface {
	Refresh() error
}

type SettingsHandler struct {
	DB            *gorm.DB
	MailService   *services.MailService
	CaddyManager  CaddyConfigManager // For triggering config reload on security settings change
	Cerberus      CacheInvalidator   // For invalidating cache on security settings change
	SecuritySvc   *services.SecurityService
	crowdsec      CrowdsecLifecycle
	browserOrigin BrowserOriginRefresher
	DataRoot      string
	// aclMode is the static access-control mode of the configuration, used by the management lock-out guard.
	aclMode string
	// geoip decides country lists in the management lock-out guard. Set with SetGeoIPService.
	geoip *services.GeoIPService
}

// WithACLMode sets the static access-control mode the management lock-out guard reads when no runtime switch is stored.
func (h *SettingsHandler) WithACLMode(mode string) *SettingsHandler {
	h.aclMode = mode
	return h
}

// SetGeoIPService sets the GeoIP service the management lock-out guard decides country lists with.
func (h *SettingsHandler) SetGeoIPService(geoipSvc *services.GeoIPService) {
	h.geoip = geoipSvc
}

// managementGuard returns the lock-out guard for this handler.
func (h *SettingsHandler) managementGuard() managementGuard {
	return newManagementGuard(h.DB, h.aclMode, h.geoip)
}

// WithCrowdsecLifecycle wires the CrowdSec lifecycle that the settings API drives. A typed-nil handler is not wired.
func (h *SettingsHandler) WithCrowdsecLifecycle(l CrowdsecLifecycle) *SettingsHandler {
	h.crowdsec = LifecycleOrNil(l)
	return h
}

// WithBrowserOriginRefresher wires the guard that trusts the configured public address. Saving that setting refreshes it.
func (h *SettingsHandler) WithBrowserOriginRefresher(r BrowserOriginRefresher) *SettingsHandler {
	h.browserOrigin = r
	return h
}

// reapplyForPublicURL re-applies the proxy configuration after the public URL changed. The sign-in gateway readiness
// depends on the public URL, so the generated config must follow it. The apply is best effort: a refused apply is
// logged, and Caddy keeps the configuration it already has until the next successful apply.
func (h *SettingsHandler) reapplyForPublicURL(ctx context.Context) {
	if h.CaddyManager == nil {
		return
	}
	if err := applyProxyConfigDetached(ctx, h.CaddyManager, proxyApplyTimeout); err != nil {
		logger.Log().WithError(err).Warn("Failed to re-apply Caddy config after the public URL changed")
	}
}

// refreshBrowserOrigin rebuilds the origin check after a public address write. The write is already stored, so a
// failed refresh is logged and the guard keeps trusting no extra origin until the next successful refresh.
func (h *SettingsHandler) refreshBrowserOrigin() {
	if h.browserOrigin == nil {
		return
	}
	if err := h.browserOrigin.Refresh(); err != nil {
		logger.Log().WithError(err).Warn("Failed to refresh the browser origin check after a public URL change")
	}
}

const (
	settingCaddyKeepaliveIdle     = "caddy.keepalive_idle"
	settingCaddyKeepaliveCount    = "caddy.keepalive_count"
	minCaddyKeepaliveIdleDuration = time.Second
	maxCaddyKeepaliveIdleDuration = 24 * time.Hour
	minCaddyKeepaliveCount        = 1
	maxCaddyKeepaliveCount        = 100
)

func NewSettingsHandler(db *gorm.DB) *SettingsHandler {
	return &SettingsHandler{
		DB:          db,
		MailService: services.NewMailService(db),
	}
}

// NewSettingsHandlerWithDeps creates a SettingsHandler with all dependencies for config reload
func NewSettingsHandlerWithDeps(db *gorm.DB, caddyMgr CaddyConfigManager, cerberus CacheInvalidator, securitySvc *services.SecurityService, dataRoot string) *SettingsHandler {
	return &SettingsHandler{
		DB:           db,
		MailService:  services.NewMailService(db),
		CaddyManager: caddyMgr,
		Cerberus:     cerberus,
		SecuritySvc:  securitySvc,
		DataRoot:     dataRoot,
	}
}

// adminOnlySettingKeys are the settings only administrators may read: the admin allow-list and the mail server details.
// Other callers receive <key>.has_value in place of each one.
var adminOnlySettingKeys = []string{
	"security.admin_whitelist",
	"smtp_host",
	"smtp_port",
	"smtp_username",
	"smtp_from_address",
	"smtp_encryption",
}

// settingsResponseMap converts settings to the map the settings endpoints answer with. Sensitive values are masked with
// a has_secret flag and a last_updated time. For a caller that is not an administrator, the admin-only keys are left out
// and each one is replaced by <key>.has_value.
func settingsResponseMap(settings []models.Setting, admin bool) map[string]any {
	settingsMap := make(map[string]any, len(settings))
	for _, s := range settings {
		if !admin && slices.Contains(adminOnlySettingKeys, s.Key) {
			settingsMap[s.Key+".has_value"] = strings.TrimSpace(s.Value) != ""
			continue
		}
		if isSensitiveSettingKey(s.Key) {
			hasSecret := strings.TrimSpace(s.Value) != ""
			settingsMap[s.Key] = "********"
			settingsMap[s.Key+".has_secret"] = hasSecret
			settingsMap[s.Key+".last_updated"] = s.UpdatedAt.UTC().Format(time.RFC3339)
			continue
		}

		settingsMap[s.Key] = s.Value
	}
	return settingsMap
}

// GetSettings returns all settings. The admin-only keys are answered to administrators only.
func (h *SettingsHandler) GetSettings(c *gin.Context) {
	var settings []models.Setting
	if err := h.DB.Find(&settings).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch settings"})
		return
	}
	settings = filterInternalSettings(settings)

	c.JSON(http.StatusOK, settingsResponseMap(settings, isAdmin(c)))
}

// internalSettingPrefixes lists key prefixes reserved for server-managed rows:
// one-time migration markers ("migration.") and the database maintenance flag
// and state ("maintenance.", GH #1422). They are never returned by the settings
// API and can never be written through it; the maintenance flag is only
// settable through its dedicated endpoints.
var internalSettingPrefixes = []string{"migration.", "maintenance."}

// internalSettingKeys lists exact keys reserved for server-managed rows: the trusted proxy list and the access lists that
// protect Charon's own interface. They are hidden and refused like the prefixes above.
var internalSettingKeys = []string{security.TrustedProxiesSettingKey, security.ManagementListsSettingKey}

// smtpPasswordSettingKeys are the settings rows that hold the SMTP password. The typed SMTP
// endpoint is the only writer.
var smtpPasswordSettingKeys = []string{services.SettingKeySMTPPassword, services.SettingKeySMTPPasswordEnc}

// isSMTPPasswordSettingKey reports whether key is one of the SMTP password rows.
func isSMTPPasswordSettingKey(key string) bool {
	return slices.Contains(smtpPasswordSettingKeys, strings.ToLower(strings.TrimSpace(key)))
}

// respondUseTypedSMTPSettings refuses a generic write of an SMTP password row.
func respondUseTypedSMTPSettings(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error":      "SMTP settings must be updated via POST /api/v1/settings/smtp",
		"error_code": "use_typed_smtp_settings_endpoint",
	})
}

// isInternalSettingKey reports whether key is reserved. It matches on the
// normalized key prefix only, never on the client-supplied Category.
func isInternalSettingKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, reserved := range internalSettingKeys {
		if normalized == reserved {
			return true
		}
	}
	for _, prefix := range internalSettingPrefixes {
		if strings.HasPrefix(normalized, prefix) {
			return true
		}
	}
	return false
}

// filterInternalSettings drops reserved rows from a settings listing.
func filterInternalSettings(settings []models.Setting) []models.Setting {
	visible := make([]models.Setting, 0, len(settings))
	for _, s := range settings {
		if !isInternalSettingKey(s.Key) {
			visible = append(visible, s)
		}
	}
	return visible
}

func respondReservedSettingKey(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{
		"error":      "setting key is reserved",
		"error_code": "reserved_setting_key",
	})
}

func isSensitiveSettingKey(key string) bool {
	normalizedKey := strings.ToLower(strings.TrimSpace(key))

	sensitiveFragments := []string{
		"password",
		"secret",
		"token",
		"api_key",
		"apikey",
		"webhook",
		// Covers backup.encryption_passphrase_enc (Issue #32 spec §3.4.4)
		// and any future *.passphrase* setting without special-casing one
		// key name.
		"passphrase",
	}

	for _, fragment := range sensitiveFragments {
		if strings.Contains(normalizedKey, fragment) {
			return true
		}
	}

	return false
}

type UpdateSettingRequest struct {
	Key      string `json:"key" binding:"required"`
	Value    string `json:"value"`
	Category string `json:"category"`
	Type     string `json:"type"`
}

const (
	codeCrowdsecSettingUseSwitch = "crowdsec_setting_use_switch"
	codeInvalidCrowdsecSetting   = "invalid_crowdsec_setting"
	msgCrowdsecSettingUseSwitch  = "Turn CrowdSec on or off with the CrowdSec switch, not the settings API."
	msgCrowdsecBulkUseSwitch     = "Turn CrowdSec on or off with the CrowdSec switch, not the bulk settings update."
	msgInvalidCrowdsecSetting    = "security.crowdsec.enabled must be true or false."
)

// updateCrowdsecEnabledSetting handles a write to the enabled key. "true" and "false" start or stop the engine
// through the lifecycle. An empty value means "absent": the decision that would apply without the key is
// computed, and the engine changes only when it differs from the current decision. The empty value is never
// stored first, so a refusal or a failure leaves the stored state as it was.
func (h *SettingsHandler) updateCrowdsecEnabledSetting(c *gin.Context, value string) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		h.switchCrowdsecFromSetting(c, true)
	case "false":
		h.switchCrowdsecFromSetting(c, false)
	case "":
		h.reconcileAbsentCrowdsecSetting(c)
	default:
		respondCoded(c, http.StatusBadRequest, codeInvalidCrowdsecSetting, msgInvalidCrowdsecSetting, nil)
	}
}

// reconcileAbsentCrowdsecSetting makes the engine match the decision that applies with the enabled key absent.
// When both decisions agree it changes nothing and answers the stored setting.
func (h *SettingsHandler) reconcileAbsentCrowdsecSetting(c *gin.Context) {
	row, err := defaultSecurityConfigOrZero(h.DB)
	if err != nil {
		logger.Log().WithError(err).Error("Failed to read the default SecurityConfig for the CrowdSec setting")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read CrowdSec setting"})
		return
	}
	// With the enabled setting absent, the default row alone decides.
	want := models.CrowdSecRowEnabled(row)
	have, err := models.CrowdSecEnabled(h.DB, row)
	if err != nil {
		logger.Log().WithError(err).Error("Failed to resolve the CrowdSec setting")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read CrowdSec setting"})
		return
	}
	if want == have {
		h.respondCrowdsecSetting(c)
		return
	}
	h.switchCrowdsecFromSetting(c, want)
}

// switchCrowdsecFromSetting starts or stops the engine through the lifecycle and answers the stored setting.
// Every refusal and failure is answered by the shared lifecycle mapping, and nothing is written here.
func (h *SettingsHandler) switchCrowdsecFromSetting(c *gin.Context, enable bool) {
	if h.crowdsec == nil {
		respondCoded(c, http.StatusServiceUnavailable, codeCrowdsecUnavailable, msgCrowdsecUnavailable, nil)
		return
	}
	var err error
	if enable {
		_, err = h.crowdsec.StartCrowdSec(c.Request.Context())
	} else {
		_, err = h.crowdsec.StopCrowdSec(c.Request.Context())
	}
	if err != nil {
		respondCrowdsecLifecycleError(c, err)
		return
	}
	h.respondCrowdsecSetting(c)
}

// respondCrowdsecSetting answers the stored enabled setting. An absent row is answered as an empty value, in the
// same shape as a stored setting.
func (h *SettingsHandler) respondCrowdsecSetting(c *gin.Context) {
	var setting models.Setting
	err := h.DB.Where("key = ?", models.CrowdSecEnabledSettingKey).First(&setting).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusOK, models.Setting{Key: models.CrowdSecEnabledSettingKey})
		return
	}
	if err != nil {
		logger.Log().WithError(err).Error("Failed to read the CrowdSec setting")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read CrowdSec setting"})
		return
	}
	c.JSON(http.StatusOK, setting)
}

// defaultSecurityConfigOrZero returns the default SecurityConfig row, or the zero value when no row exists yet.
func defaultSecurityConfigOrZero(db *gorm.DB) (models.SecurityConfig, error) {
	row, err := models.FindDefaultSecurityConfig(db)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.SecurityConfig{}, nil
	}
	if err != nil {
		return models.SecurityConfig{}, fmt.Errorf("find default security config: %w", err)
	}
	return row, nil
}

// UpdateSetting updates or creates a setting.
func (h *SettingsHandler) UpdateSetting(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req UpdateSettingRequest
	if !bindJSON(c, &req) {
		return
	}

	if isInternalSettingKey(req.Key) {
		respondReservedSettingKey(c)
		return
	}

	// The CrowdSec switch settings are owned by the CrowdSec lifecycle: the lifecycle writes them, so this
	// request is answered by it and nothing is upserted here.
	switch req.Key {
	case models.CrowdSecRetiredModeSettingKey:
		respondCoded(c, http.StatusBadRequest, codeCrowdsecSettingUseSwitch, msgCrowdsecSettingUseSwitch, nil)
		return
	case models.CrowdSecEnabledSettingKey:
		h.updateCrowdsecEnabledSetting(c, req.Value)
		return
	}

	// backup.* settings carry side effects (BackupService.Reschedule, cron
	// validation) that only the typed /api/v1/backups/settings endpoint
	// owns (Issue #32 spec §3.4.4) — reject generic writes so a write here
	// can never silently desync the persisted value from what the cron
	// scheduler is actually running.
	if strings.HasPrefix(req.Key, "backup.") {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":      "backup settings must be updated via PUT /api/v1/backups/settings",
			"error_code": "use_typed_backup_settings_endpoint",
		})
		return
	}

	// The SMTP password keys are sealed by the typed SMTP endpoint only.
	if isSMTPPasswordSettingKey(req.Key) {
		respondUseTypedSMTPSettings(c)
		return
	}

	if req.Key == "security.admin_whitelist" {
		if err := services.ValidateAdminWhitelist(req.Value); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid admin_whitelist: %v", err)})
			return
		}
		if refuseAdminAllowList(c, h.managementGuard(), req.Value) {
			return
		}
	}

	// The module switches are written through the shared module writer, with the same proxy apply and restore as the
	// toggle routes.
	if req.Key == models.SecurityACLEnabledSettingKey {
		if on, recognised := models.ParseModuleSettingValue(req.Value); recognised && on && !allowACLEnable(c, h.managementGuard()) {
			return
		}
	}

	if models.IsSecurityModuleKey(req.Key) || models.IsCerberusSwitchKey(req.Key) {
		setting, ok := h.writeSwitchSetting(c, req.Key, req.Value)
		if ok {
			c.JSON(http.StatusOK, setting)
		}
		return
	}

	// uptime.* tuning knobs are plain integers with fixed bounds (§3.6.1).
	// They have no cron/side-effect coupling, so the generic endpoint owns
	// them — it just enforces the range here.
	if strings.HasPrefix(req.Key, "uptime.") {
		if err := validateUptimeSetting(req.Key, req.Value); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":      err.Error(),
				"error_code": "invalid_uptime_setting",
			})
			return
		}
	}

	if err := services.ValidateAPIRateLimitSetting(req.Key, req.Value); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":      err.Error(),
			"error_code": "invalid_rate_limit_setting",
		})
		return
	}

	if err := validateOptionalKeepaliveSetting(req.Key, req.Value); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	setting := models.Setting{
		Key:   req.Key,
		Value: req.Value,
	}

	if req.Category != "" {
		setting.Category = req.Category
	}
	if req.Type != "" {
		setting.Type = req.Type
	}

	if strings.HasPrefix(req.Key, "security.") {
		if !h.saveSecuritySetting(c, &setting, auditActor(c)) {
			return
		}
		c.JSON(http.StatusOK, setting)
		return
	}

	// Upsert
	if err := h.DB.Where(models.Setting{Key: req.Key}).Assign(setting).FirstOrCreate(&setting).Error; err != nil {
		if respondPermissionError(c, h.SecuritySvc, "settings_save_failed", err, h.DataRoot) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save setting"})
		return
	}

	if req.Key == utils.PublicURLSettingKey {
		h.refreshBrowserOrigin()
		h.reapplyForPublicURL(c.Request.Context())
	}

	c.JSON(http.StatusOK, setting)
}

// errAdminWhitelistSave marks a failure to store security.admin_whitelist in the default security config row.
var errAdminWhitelistSave = errors.New("admin whitelist save failed")

// saveSecuritySetting stores one security.* setting with its proxy apply as one unit. The setting is written in a
// write-locked transaction together with the default row's allow-list for security.admin_whitelist. Then the Cerberus
// cache is invalidated and the proxy applied; a refused apply restores the stored state and answers 500. It reports
// whether the caller may answer success.
func (h *SettingsHandler) saveSecuritySetting(c *gin.Context, setting *models.Setting, actor string) bool {
	snapshot, err := writeModuleState(h.DB, []string{setting.Key}, func(tx *gorm.DB, _ *models.SecurityConfig) error {
		if err := tx.Where(models.Setting{Key: setting.Key}).Assign(*setting).FirstOrCreate(setting).Error; err != nil {
			return err
		}
		if setting.Key == "security.admin_whitelist" {
			if err := syncAdminWhitelistTx(tx, actor, setting.Value); err != nil {
				return fmt.Errorf("%w: %w", errAdminWhitelistSave, err)
			}
		}
		return nil
	})
	if err != nil {
		h.respondSecuritySettingSaveError(c, err)
		return false
	}

	if h.Cerberus != nil {
		h.Cerberus.InvalidateCache()
	}
	if err := applyOrRestoreModuleState(c.Request.Context(), h.CaddyManager, h.DB, h.Cerberus, snapshot); err != nil {
		logger.Log().WithError(err).Warn("Failed to reload Caddy config after security setting change")
		c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
		return false
	}
	logger.Log().WithField("setting_key", sanitizeForLog(setting.Key)).Info("Caddy config reloaded after security setting change")
	return true
}

// respondSecuritySettingSaveError answers a failed security.* setting write: an invalid allow-list with 400, a
// permission problem through the permission responder, and any other failure with 500.
func (h *SettingsHandler) respondSecuritySettingSaveError(c *gin.Context, err error) {
	if errors.Is(err, services.ErrInvalidAdminCIDR) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid admin_whitelist"})
		return
	}
	if respondPermissionError(c, h.SecuritySvc, "settings_save_failed", err, h.DataRoot) {
		return
	}
	if errors.Is(err, errAdminWhitelistSave) {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update security config"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save setting"})
}

// switches returns the switch writer over this handler's database, proxy and Cerberus cache.
func (h *SettingsHandler) switches() switchWriter {
	return switchWriter{db: h.DB, caddy: h.CaddyManager, cerberus: h.Cerberus}
}

// writeSwitchSetting stores a security switch from the generic settings API: a module key or the Cerberus switch. The
// value must be true or false, after surrounding whitespace is ignored. The write and the proxy apply are one unit (see
// switchWriter). It returns the stored setting, or false after answering the request.
func (h *SettingsHandler) writeSwitchSetting(c *gin.Context, key, value string) (models.Setting, bool) {
	on, recognised := models.ParseModuleSettingValue(value)
	if !recognised {
		c.JSON(http.StatusBadRequest, gin.H{"error": key + " must be true or false"})
		return models.Setting{}, false
	}

	setting, err := h.switches().write(c.Request.Context(), key, on, auditActor(c))
	switch {
	case errors.Is(err, errSwitchApplyFailed):
		c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
		return models.Setting{}, false
	case err != nil:
		if respondPermissionError(c, h.SecuritySvc, "settings_save_failed", err, h.DataRoot) {
			return models.Setting{}, false
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save setting"})
		return models.Setting{}, false
	}
	return setting, true
}

// updateKeys returns the keys of a flattened settings batch.
func updateKeys(updates map[string]string) []string {
	keys := make([]string, 0, len(updates))
	for key := range updates {
		keys = append(keys, key)
	}
	return keys
}

// PatchConfig updates multiple configuration settings at once
// PATCH /api/v1/config
// Requires admin authentication
func (h *SettingsHandler) PatchConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// Parse nested configuration structure
	var configUpdates map[string]interface{}
	if !bindJSON(c, &configUpdates) {
		return
	}

	// Flatten nested configuration into key-value pairs
	// Example: {"security": {"admin_whitelist": "..."}} -> "security.admin_whitelist": "..."
	updates := make(map[string]string)
	flattenConfig(configUpdates, "", updates)

	for key := range updates {
		if isInternalSettingKey(key) {
			respondReservedSettingKey(c)
			return
		}
	}

	// The CrowdSec switch settings are refused here too, after flattening so the nested spelling is caught.
	for _, key := range []string{models.CrowdSecEnabledSettingKey, models.CrowdSecRetiredModeSettingKey} {
		if _, found := updates[key]; found {
			respondCoded(c, http.StatusBadRequest, codeCrowdsecSettingUseSwitch, msgCrowdsecBulkUseSwitch, nil)
			return
		}
	}

	for _, key := range smtpPasswordSettingKeys {
		if _, found := updates[key]; found {
			respondUseTypedSMTPSettings(c)
			return
		}
	}

	adminWhitelist, hasAdminWhitelist := updates["security.admin_whitelist"]
	if hasAdminWhitelist && refuseAdminAllowList(c, h.managementGuard(), adminWhitelist) {
		return
	}

	// Security switches (module keys and the Cerberus switch) must be true or false. They are refused here, before any write,
	// and written through writeModuleToggle.
	switchValues := make(map[string]bool)
	for key, value := range updates {
		if !models.IsSecurityModuleKey(key) && !models.IsCerberusSwitchKey(key) {
			continue
		}
		on, recognised := models.ParseModuleSettingValue(value)
		if !recognised {
			c.JSON(http.StatusBadRequest, gin.H{"error": key + " must be true or false"})
			return
		}
		switchValues[key] = on
	}

	// Turning the ACL on from an address the admin allow-list excludes is refused before any write.
	if on, found := switchValues[models.SecurityACLEnabledSettingKey]; found && on && !allowACLEnable(c, h.managementGuard()) {
		return
	}

	// Validate the whole batch before opening the transaction so an invalid
	// uptime.* value can never produce a partial write.
	if err := validateUptimeUpdates(updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":      err.Error(),
			"error_code": "invalid_uptime_setting",
		})
		return
	}
	if err := validateAPIRateLimitUpdates(updates); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":      err.Error(),
			"error_code": "invalid_rate_limit_setting",
		})
		return
	}

	// The batch and its pre-image are taken under the shared write lock, so a module switch and the rows it mirrors are
	// written together and a failed proxy apply can put the pre-image back.
	actor := auditActor(c)
	snapshot, err := writeModuleState(h.DB, updateKeys(updates), func(tx *gorm.DB, _ *models.SecurityConfig) error {
		for key, value := range updates {
			if key == "security.admin_whitelist" {
				if err := services.ValidateAdminWhitelist(value); err != nil {
					return fmt.Errorf("invalid admin_whitelist: %w", err)
				}
			}

			if err := validateOptionalKeepaliveSetting(key, value); err != nil {
				return err
			}

			if on, isSwitch := switchValues[key]; isSwitch {
				if err := writeModuleToggle(tx, key, on, actor); err != nil {
					return err
				}
				continue
			}

			setting := models.Setting{
				Key:      key,
				Value:    value,
				Category: strings.Split(key, ".")[0],
				Type:     "string",
			}

			if err := tx.Where(models.Setting{Key: key}).Assign(setting).FirstOrCreate(&setting).Error; err != nil {
				return fmt.Errorf("save setting %s: %w", key, err)
			}
		}

		if hasAdminWhitelist {
			if err := syncAdminWhitelistTx(tx, actor, adminWhitelist); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, services.ErrInvalidAdminCIDR) || strings.Contains(err.Error(), "invalid admin_whitelist") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid admin_whitelist"})
			return
		}
		if strings.Contains(err.Error(), "invalid caddy.keepalive_idle") || strings.Contains(err.Error(), "invalid caddy.keepalive_count") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if respondPermissionError(c, h.SecuritySvc, "settings_save_failed", err, h.DataRoot) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save settings"})
		return
	}

	if _, changedPublicURL := updates[utils.PublicURLSettingKey]; changedPublicURL {
		h.refreshBrowserOrigin()
		h.reapplyForPublicURL(c.Request.Context())
	}

	// Trigger cache invalidation and Caddy reload for security settings
	needsReload := false
	for key := range updates {
		if strings.HasPrefix(key, "security.") || models.IsCerberusSwitchKey(key) {
			needsReload = true
			break
		}
	}

	if needsReload {
		// Invalidate Cerberus cache
		if h.Cerberus != nil {
			h.Cerberus.InvalidateCache()
		}

		// Trigger sync Caddy config reload so callers can rely on deterministic applied state
		if h.CaddyManager != nil {
			if err := applyOrRestoreModuleState(c.Request.Context(), h.CaddyManager, h.DB, h.Cerberus, snapshot); err != nil {
				logger.Log().WithError(err).Warn("Failed to reload Caddy config after security settings change")
				c.JSON(http.StatusInternalServerError, gin.H{"error": msgModuleApplyFailed})
				return
			}

			logger.Log().Info("Caddy config reloaded after security settings change")
		}
	}

	// Return current config state
	var settings []models.Setting
	if err := h.DB.Find(&settings).Error; err != nil {
		if respondPermissionError(c, h.SecuritySvc, "settings_save_failed", err, h.DataRoot) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch updated config"})
		return
	}
	settings = filterInternalSettings(settings)

	// The reply masks the same secrets GET /settings masks. The caller is an administrator (the route is admin-only).
	c.JSON(http.StatusOK, settingsResponseMap(settings, true))
}

// flattenConfig converts nested map to flat key-value pairs with dot notation
func flattenConfig(config map[string]interface{}, prefix string, result map[string]string) {
	for k, v := range config {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}

		switch value := v.(type) {
		case map[string]interface{}:
			flattenConfig(value, key, result)
		case string:
			result[key] = value
		default:
			result[key] = fmt.Sprintf("%v", value)
		}
	}
}

// uptimeSettingBounds holds the inclusive [min, max] range for each writable
// uptime.* integer setting (spec §3.6.1). Keys absent from this map are not
// recognised uptime settings and are rejected.
var uptimeSettingBounds = map[string][2]int{
	"uptime.default_interval_seconds": {30, 86400},
	"uptime.worker_pool_size":         {1, 200},
	"uptime.heartbeat_retention_days": {services.UptimeRetentionMinDays, services.UptimeRetentionMaxDays},
}

// validateUptimeSetting enforces the integer bounds for a uptime.* key.
func validateUptimeSetting(key, value string) error {
	bounds, ok := uptimeSettingBounds[key]
	if !ok {
		return fmt.Errorf("unknown uptime setting %q", key)
	}

	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s must be an integer", key)
	}
	if n < bounds[0] || n > bounds[1] {
		return fmt.Errorf("%s must be between %d and %d", key, bounds[0], bounds[1])
	}
	return nil
}

// validateUptimeUpdates enforces validateUptimeSetting on every uptime.* key of
// a flattened batch update.
func validateUptimeUpdates(updates map[string]string) error {
	for key, value := range updates {
		if !strings.HasPrefix(key, "uptime.") {
			continue
		}
		if err := validateUptimeSetting(key, value); err != nil {
			return err
		}
	}
	return nil
}

// validateAPIRateLimitUpdates enforces services.ValidateAPIRateLimitSetting on every key of a flattened batch update.
func validateAPIRateLimitUpdates(updates map[string]string) error {
	for key, value := range updates {
		if err := services.ValidateAPIRateLimitSetting(key, value); err != nil {
			return err
		}
	}
	return nil
}

func validateOptionalKeepaliveSetting(key, value string) error {
	switch key {
	case settingCaddyKeepaliveIdle:
		return validateKeepaliveIdleValue(value)
	case settingCaddyKeepaliveCount:
		return validateKeepaliveCountValue(value)
	default:
		return nil
	}
}

func validateKeepaliveIdleValue(value string) error {
	idle := strings.TrimSpace(value)
	if idle == "" {
		return nil
	}

	d, err := time.ParseDuration(idle)
	if err != nil {
		return fmt.Errorf("invalid caddy.keepalive_idle")
	}

	if d < minCaddyKeepaliveIdleDuration || d > maxCaddyKeepaliveIdleDuration {
		return fmt.Errorf("invalid caddy.keepalive_idle")
	}

	return nil
}

func validateKeepaliveCountValue(value string) error {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return nil
	}

	count, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid caddy.keepalive_count")
	}

	if count < minCaddyKeepaliveCount || count > maxCaddyKeepaliveCount {
		return fmt.Errorf("invalid caddy.keepalive_count")
	}

	return nil
}

// syncAdminWhitelist stores the admin allow-list on the default security row. Only that column is written.
// syncAdminWhitelistTx stores the admin allow-list inside the caller's write transaction, so the save commits or rolls
// back with the caller's other writes. Only the allow-list column is written.
func syncAdminWhitelistTx(tx *gorm.DB, actor, whitelist string) error {
	_, err := services.NewSecurityService(tx).ApplyUpdateTx(tx, actor, models.DefaultSecurityConfigName, services.SecurityConfigUpdate{AdminWhitelist: &whitelist})
	return err
}

// SMTPConfigRequest represents the request body for SMTP configuration.
type SMTPConfigRequest struct {
	Host        string `json:"host" binding:"required"`
	Port        int    `json:"port" binding:"required,min=1,max=65535"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	FromAddress string `json:"from_address" binding:"required,email"`
	Encryption  string `json:"encryption" binding:"required,oneof=none ssl starttls"`
}

// GetSMTPConfig returns the current SMTP configuration.
func (h *SettingsHandler) GetSMTPConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	config, err := h.MailService.GetSMTPConfig()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to fetch SMTP configuration"})
		return
	}

	// Don't expose the password
	c.JSON(http.StatusOK, gin.H{
		"host":         config.Host,
		"port":         config.Port,
		"username":     config.Username,
		"password":     MaskPassword(config.Password),
		"from_address": config.FromAddress,
		"encryption":   config.Encryption,
		"configured":   config.Host != "" && config.FromAddress != "",
	})
}

// MaskPassword masks the password for display.
func MaskPassword(password string) string {
	if password == "" {
		return ""
	}
	return "********"
}

// MaskPasswordForTest is an alias for testing.
func MaskPasswordForTest(password string) string {
	return MaskPassword(password)
}

// UpdateSMTPConfig updates the SMTP configuration.
func (h *SettingsHandler) UpdateSMTPConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var req SMTPConfigRequest
	if !bindJSON(c, &req) {
		return
	}

	// If password is masked (i.e., unchanged), keep the existing password
	if req.Password == "********" || req.Password == "" {
		existingConfig, err := h.MailService.GetSMTPConfig()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the stored SMTP password"})
			return
		}
		req.Password = existingConfig.Password
	}

	config := &services.SMTPConfig{
		Host:        req.Host,
		Port:        req.Port,
		Username:    req.Username,
		Password:    req.Password,
		FromAddress: req.FromAddress,
		Encryption:  req.Encryption,
	}

	if err := h.MailService.SaveSMTPConfig(config); err != nil {
		if respondPermissionError(c, h.SecuritySvc, "smtp_save_failed", err, h.DataRoot) {
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save SMTP configuration: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "SMTP configuration saved successfully"})
}

// TestSMTPConfig tests the SMTP connection.
func (h *SettingsHandler) TestSMTPConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	if err := h.MailService.TestConnection(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "SMTP connection successful",
	})
}

// SendTestEmail sends a test email to verify the SMTP configuration.
func (h *SettingsHandler) SendTestEmail(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	type TestEmailRequest struct {
		To string `json:"to" binding:"required,email"`
	}

	var req TestEmailRequest
	if !bindJSON(c, &req) {
		return
	}

	htmlBody := `
<!DOCTYPE html>
<html>
<head>
    <title>Test Email</title>
</head>
<body style="font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, 'Helvetica Neue', Arial, sans-serif;">
    <div style="max-width: 600px; margin: 0 auto; padding: 20px;">
        <h2 style="color: #333;">Test Email from Charon</h2>
        <p>If you received this email, your SMTP configuration is working correctly!</p>
        <p style="color: #666; font-size: 12px;">This is an automated test email.</p>
    </div>
</body>
</html>
`

	// req.To is validated as RFC 5321 email via gin binding:"required,email".
	// SendEmail enforces validateEmailRecipients + net/mail.ParseAddress + rejectCRLF as defence-in-depth.
	// Suppression annotations are on the SMTP sinks in mail_service.go.
	if err := h.MailService.SendEmail(c.Request.Context(), []string{req.To}, "Charon - Test Email", htmlBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Test email sent successfully",
	})
}

// ValidatePublicURL validates a URL is properly formatted for use as the application URL.
func (h *SettingsHandler) ValidatePublicURL(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	type ValidateURLRequest struct {
		URL string `json:"url" binding:"required"`
	}

	var req ValidateURLRequest
	if !bindJSON(c, &req) {
		return
	}

	normalized, warning, err := utils.ValidateURL(req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"valid": false,
			"error": "URL must start with http:// or https:// and cannot include path components",
		})
		return
	}

	response := gin.H{
		"valid":      true,
		"normalized": normalized,
	}

	if warning != "" {
		response["warning"] = warning
	}

	c.JSON(http.StatusOK, response)
}

// TestPublicURL performs a server-side connectivity test with comprehensive SSRF protection.
// This endpoint implements defense-in-depth security:
// 1. Format validation: Ensures valid HTTP/HTTPS URLs without path components
// 2. SSRF validation: Pre-validates DNS resolution and blocks private/reserved IPs
// 3. Runtime protection: ssrfSafeDialer validates IPs again at connection time
// This multi-layer approach satisfies both static analysis (CodeQL) and runtime security.
func (h *SettingsHandler) TestPublicURL(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	// Parse request body
	type TestURLRequest struct {
		URL string `json:"url" binding:"required"`
	}

	var req TestURLRequest
	if !bindJSON(c, &req) {
		return
	}

	// Step 1: Format validation (scheme, no paths)
	_, _, err := utils.ValidateURL(req.URL)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// Step 2: SSRF validation (breaks CodeQL taint chain)
	// This explicitly validates against private IPs, loopback, link-local,
	// and cloud metadata endpoints before any network connection is made.
	validatedURL, err := security.ValidateExternalURL(req.URL, security.WithAllowHTTP())
	if err != nil {
		// Count the refusal in the same series a connectivity test uses, so a refused private address is visible on /metrics.
		utils.RecordURLRefusal(err)
		// Return 200 OK for security blocks (maintains existing API behavior)
		c.JSON(http.StatusOK, gin.H{
			"reachable": false,
			"latency":   0,
			"error":     err.Error(),
		})
		return
	}

	// Step 3: Connectivity test with runtime SSRF protection
	reachable, latency, err := utils.TestURLConnectivity(validatedURL)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"reachable": false,
			"error":     err.Error(),
		})
		return
	}

	// Return success response
	c.JSON(http.StatusOK, gin.H{
		"reachable": reachable,
		"latency":   latency,
	})
}
