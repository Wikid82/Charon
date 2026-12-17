package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/styxworks/charon/backend/internal/database"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"gorm.io/gorm"
)

// SecurityHeadersHandler manages security header profiles
type SecurityHeadersHandler struct {
	db           *gorm.DB
	caddyManager CaddyConfigManager
	service      *services.SecurityHeadersService
}

// NewSecurityHeadersHandler creates a new handler
func NewSecurityHeadersHandler(db *gorm.DB, caddyManager CaddyConfigManager) *SecurityHeadersHandler {
	return &SecurityHeadersHandler{
		db:           db,
		caddyManager: nilIfTypedNil(caddyManager),
		service:      services.NewSecurityHeadersService(db),
	}
}

// profileByUUID returns the stored profile with the given uuid. A value that is not a uuid matches no profile.
func (h *SecurityHeadersHandler) profileByUUID(ref string) (models.SecurityHeaderProfile, error) {
	var profile models.SecurityHeaderProfile
	if _, err := uuid.Parse(ref); err != nil {
		return profile, gorm.ErrRecordNotFound
	}
	if err := h.db.Where("uuid = ?", ref).First(&profile).Error; err != nil {
		return profile, fmt.Errorf("read security header profile: %w", err)
	}
	return profile, nil
}

// countHostsUsing returns how many proxy hosts use the profile with the given id.
func (h *SecurityHeadersHandler) countHostsUsing(profileID uint) (int64, error) {
	var count int64
	if err := h.db.Model(&models.ProxyHost{}).Where("security_header_profile_id = ?", profileID).Count(&count).Error; err != nil {
		return 0, fmt.Errorf("count proxy hosts using security header profile %d: %w", profileID, err)
	}
	return count, nil
}

// respondProfileLookupError answers a failed profile lookup: 404 when no profile matches, 500 otherwise.
func respondProfileLookupError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

// ListProfiles returns all security header profiles
// GET /api/v1/security/headers/profiles
func (h *SecurityHeadersHandler) ListProfiles(c *gin.Context) {
	var profiles []models.SecurityHeaderProfile
	if err := h.db.Order("is_preset DESC, name ASC").Find(&profiles).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"profiles": profiles})
}

// GetProfile returns a single profile by its uuid
// GET /api/v1/security/headers/profiles/:uuid
func (h *SecurityHeadersHandler) GetProfile(c *gin.Context) {
	profile, err := h.profileByUUID(c.Param("uuid"))
	if err != nil {
		respondProfileLookupError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"profile": profile})
}

// CreateProfile creates a new security header profile. The fields the client sends are stored as sent, so an option
// switched off on create stays off. The client cannot mark a profile as a preset.
// POST /api/v1/security/headers/profiles
func (h *SecurityHeadersHandler) CreateProfile(c *gin.Context) {
	raw, err := c.GetRawData()
	if err != nil {
		if respondIfBodyTooLarge(c, err) {
			return
		}
		respondInvalidRequest(c, err, nil)
		return
	}
	var req models.SecurityHeaderProfile
	if err := json.Unmarshal(raw, &req); err != nil {
		respondInvalidRequest(c, err, &req)
		return
	}
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sent); err != nil {
		respondInvalidRequest(c, err, &sent)
		return
	}

	// Validate name is provided
	if req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}

	req.IsPreset = false
	req.PresetType = ""
	req.UUID = uuid.New().String()

	// Calculate security score
	scoreResult := services.CalculateSecurityScore(&req)
	req.SecurityScore = scoreResult.TotalScore

	if err := h.db.Transaction(func(tx *gorm.DB) error {
		columns, colErr := services.SentDefaultColumns(tx, &models.SecurityHeaderProfile{}, requestKeys(sent))
		if colErr != nil {
			return colErr
		}
		return services.CreateKeepingSent(tx, &req, columns)
	}); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"profile": req})
}

// UpdateProfile updates an existing profile. A save that the proxy refuses is put back when a host uses the profile.
// PUT /api/v1/security/headers/profiles/:uuid
func (h *SecurityHeadersHandler) UpdateProfile(c *gin.Context) {
	existing, err := h.profileByUUID(c.Param("uuid"))
	if err != nil {
		respondProfileLookupError(c, err)
		return
	}

	// Cannot modify presets
	if existing.IsPreset {
		c.JSON(http.StatusForbidden, gin.H{"error": "cannot modify system presets"})
		return
	}

	var updates models.SecurityHeaderProfile
	if !bindJSON(c, &updates) {
		return
	}

	// Preserve ID, UUID, creation time and the preset markers, which the client cannot change
	updates.ID = existing.ID
	updates.UUID = existing.UUID
	updates.CreatedAt = existing.CreatedAt
	updates.IsPreset = existing.IsPreset
	updates.PresetType = existing.PresetType

	// Recalculate security score
	scoreResult := services.CalculateSecurityScore(&updates)
	updates.SecurityScore = scoreResult.TotalScore

	inUse, err := h.countHostsUsing(existing.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	before, written, err := services.UpdateRowAsSnapshot[models.SecurityHeaderProfile](h.db, existing.ID, func(tx *gorm.DB) error {
		return tx.Save(&updates).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	// A profile no host uses is in no proxy configuration, so nothing is applied for it.
	if inUse > 0 {
		restore := func() error { return services.RestoreRowIfUnchanged(h.db, existing.ID, before, written) }
		if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, restore); applyErr != nil {
			respondProxyApplyFailed(c, applyErr, nil)
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{"profile": written})
}

// DeleteProfile deletes a profile (not presets)
// DELETE /api/v1/security/headers/profiles/:uuid
func (h *SecurityHeadersHandler) DeleteProfile(c *gin.Context) {
	profile, err := h.profileByUUID(c.Param("uuid"))
	if err != nil {
		respondProfileLookupError(c, err)
		return
	}

	// Cannot delete presets
	if profile.IsPreset {
		c.JSON(http.StatusForbidden, gin.H{"error": "cannot delete system presets"})
		return
	}

	// Check if profile is in use by any proxy hosts
	count, err := h.countHostsUsing(profile.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("profile is in use by %d proxy host(s)", count)})
		return
	}

	if err := h.db.Delete(&profile).Error; err != nil {
		// A host assigned the profile after the count above still holds it.
		if database.IsForeignKeyViolation(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "profile is in use by one or more proxy hosts"})
			return
		}
		logger.Log().WithError(err).Error("failed to delete security header profile")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not delete the profile."})
		return
	}

	c.JSON(http.StatusOK, gin.H{"deleted": true})
}

// GetPresets returns the list of built-in presets
// GET /api/v1/security/headers/presets
func (h *SecurityHeadersHandler) GetPresets(c *gin.Context) {
	presets := h.service.GetPresets()
	c.JSON(http.StatusOK, gin.H{"presets": presets})
}

// ApplyPreset applies a preset to create/update a profile
// POST /api/v1/security/headers/presets/apply
func (h *SecurityHeadersHandler) ApplyPreset(c *gin.Context) {
	var req struct {
		PresetType string `json:"preset_type" binding:"required"`
		Name       string `json:"name" binding:"required"`
	}

	if !bindJSON(c, &req) {
		return
	}

	profile, err := h.service.ApplyPreset(req.PresetType, req.Name)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"profile": profile})
}

// CalculateScore calculates security score for given settings
// POST /api/v1/security/headers/score
func (h *SecurityHeadersHandler) CalculateScore(c *gin.Context) {
	var profile models.SecurityHeaderProfile
	if !bindJSON(c, &profile) {
		return
	}

	scoreResult := services.CalculateSecurityScore(&profile)
	c.JSON(http.StatusOK, scoreResult)
}

// ValidateCSP validates a CSP string
// POST /api/v1/security/headers/csp/validate
func (h *SecurityHeadersHandler) ValidateCSP(c *gin.Context) {
	var req struct {
		CSP string `json:"csp" binding:"required"`
	}

	if !bindJSON(c, &req) {
		return
	}

	problems := validateCSPString(req.CSP)

	c.JSON(http.StatusOK, gin.H{
		"valid":  len(problems) == 0,
		"errors": problems,
	})
}

// BuildCSP builds a CSP string from directives
// POST /api/v1/security/headers/csp/build
func (h *SecurityHeadersHandler) BuildCSP(c *gin.Context) {
	var req struct {
		Directives []models.CSPDirective `json:"directives" binding:"required"`
	}

	if !bindJSON(c, &req) {
		return
	}

	// Convert directives to map for JSON storage
	directivesMap := make(map[string][]string)
	for _, dir := range req.Directives {
		directivesMap[dir.Directive] = dir.Values
	}

	cspJSON, err := json.Marshal(directivesMap)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build CSP"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"csp": string(cspJSON)})
}

// validateCSPString performs basic validation on a CSP string
func validateCSPString(csp string) []string {
	var problems []string

	if csp == "" {
		problems = append(problems, "CSP cannot be empty")
		return problems
	}

	// Try to parse as JSON
	var directivesMap map[string][]string
	if err := json.Unmarshal([]byte(csp), &directivesMap); err != nil {
		problems = append(problems, "CSP must be valid JSON")
		return problems
	}

	// Validate known directives
	validDirectives := map[string]bool{
		"default-src":               true,
		"script-src":                true,
		"style-src":                 true,
		"img-src":                   true,
		"font-src":                  true,
		"connect-src":               true,
		"frame-src":                 true,
		"object-src":                true,
		"media-src":                 true,
		"worker-src":                true,
		"manifest-src":              true,
		"base-uri":                  true,
		"form-action":               true,
		"frame-ancestors":           true,
		"report-uri":                true,
		"report-to":                 true,
		"upgrade-insecure-requests": true,
		"block-all-mixed-content":   true,
	}

	for directive := range directivesMap {
		if !validDirectives[directive] {
			problems = append(problems, fmt.Sprintf("unknown CSP directive: %s", directive))
		}
	}

	// Warn about unsafe directives
	for directive, values := range directivesMap {
		for _, value := range values {
			if strings.Contains(value, "unsafe-inline") || strings.Contains(value, "unsafe-eval") {
				problems = append(problems, fmt.Sprintf("'%s' contains unsafe directive in %s", value, directive))
			}
		}
	}

	return problems
}
