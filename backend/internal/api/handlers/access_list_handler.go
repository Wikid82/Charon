package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
	"github.com/styxworks/charon/backend/internal/util"
	"gorm.io/gorm"
)

// AccessListHandler handles access list API requests.
type AccessListHandler struct {
	db           *gorm.DB
	service      *services.AccessListService
	caddyManager CaddyConfigManager
	// aclMode is the static access-control mode, read by the management lock-out guard.
	aclMode string
}

// WithACLMode sets the static access-control mode the management lock-out guard reads when no runtime switch is stored.
func (h *AccessListHandler) WithACLMode(mode string) *AccessListHandler {
	h.aclMode = mode
	return h
}

// NewAccessListHandler creates a new AccessListHandler without proxy apply, for callers that only manage lists.
func NewAccessListHandler(db *gorm.DB) *AccessListHandler {
	return NewAccessListHandlerWithDeps(db, nil)
}

// NewAccessListHandlerWithDeps creates an AccessListHandler that re-applies the proxy config when an edit reaches a
// list that hosts use.
func NewAccessListHandlerWithDeps(db *gorm.DB, caddyManager CaddyConfigManager) *AccessListHandler {
	return &AccessListHandler{
		db:           db,
		service:      services.NewAccessListService(db),
		caddyManager: nilIfTypedNil(caddyManager),
	}
}

// applyListEdit re-applies the proxy config after an edit to a list that a configuration uses. A list no configuration
// uses is not part of the proxy config, so nothing is applied for it. A refused apply restores the stored list and
// answers 500; it reports whether the caller may continue.
func (h *AccessListHandler) applyListEdit(c *gin.Context, inUse bool, before, written models.AccessList) bool {
	if !inUse {
		return true
	}
	err := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		return h.service.RestoreUpdated(before, written)
	})
	if err == nil {
		return true
	}
	respondProxyApplyFailed(c, err, nil)
	return false
}

// SetGeoIPService sets the GeoIP service for geo-based ACL lookups.
func (h *AccessListHandler) SetGeoIPService(geoipSvc *services.GeoIPService) {
	h.service.SetGeoIPService(geoipSvc)
}

// accessListRulesRequiredCode is the stable error_code for ErrAccessListRulesRequired; the UI maps it to a message.
const accessListRulesRequiredCode = "access_list_rules_required"

// respondAccessListSaveError answers a refused create or update with 400. Known refusals carry a stable error_code.
func respondAccessListSaveError(c *gin.Context, err error) {
	if errors.Is(err, services.ErrAccessListRulesRequired) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "error_code": accessListRulesRequiredCode})
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
}

// resolveAccessList resolves an access list by either numeric ID or UUID.
// It first attempts to parse as uint (backward compatibility), then tries UUID.
func (h *AccessListHandler) resolveAccessList(idOrUUID string) (*models.AccessList, error) {
	// Try parsing as numeric ID first (backward compatibility)
	if id, err := strconv.ParseUint(idOrUUID, 10, 32); err == nil {
		return h.service.GetByID(uint(id))
	}

	// Empty string check
	if idOrUUID == "" {
		return nil, fmt.Errorf("invalid ID or UUID")
	}

	// Try as UUID
	return h.service.GetByUUID(idOrUUID)
}

// Create handles POST /api/v1/access-lists
func (h *AccessListHandler) Create(c *gin.Context) {
	var acl models.AccessList
	if !bindJSON(c, &acl) {
		return
	}

	if err := h.service.Create(&acl); err != nil {
		respondAccessListSaveError(c, err)
		return
	}

	createdACL, err := h.service.GetByUUID(acl.UUID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusCreated, createdACL)
}

// List handles GET /api/v1/access-lists
func (h *AccessListHandler) List(c *gin.Context) {
	acls, err := h.service.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, acls)
}

// Get handles GET /api/v1/access-lists/:id
func (h *AccessListHandler) Get(c *gin.Context) {
	acl, err := h.resolveAccessList(c.Param("id"))
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusOK, acl)
}

// Update handles PUT /api/v1/access-lists/:id
func (h *AccessListHandler) Update(c *gin.Context) {
	// Resolve access list first to get the internal ID
	acl, err := h.resolveAccessList(c.Param("id"))
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	var updates models.AccessList
	if !bindJSON(c, &updates) {
		return
	}

	if h.refuseKeyOnManagementList(c, acl.ID) {
		return
	}

	// The edit is judged before it is saved: a change to a list that protects Charon's own interface must not lock the
	// calling administrator out.
	if !h.guardListEdit(c, acl.ID, &updates) {
		return
	}

	// The use is read before the save, so a failed read leaves the list as it was.
	inUse, err := h.service.InUse(acl.ID)
	if err != nil {
		middleware.GetRequestLogger(c).WithError(err).Warn("failed to read access list use before update")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	before, written, err := h.service.UpdateAsSnapshot(acl.ID, &updates)
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		respondAccessListSaveError(c, err)
		return
	}

	// A save the proxy refuses is put back, so the stored list always matches the proxy's configuration.
	if !h.applyListEdit(c, inUse, before, written) {
		return
	}

	updatedAcl, err := h.service.GetByID(acl.ID)
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusOK, updatedAcl)
}

// Delete handles DELETE /api/v1/access-lists/:id
func (h *AccessListHandler) Delete(c *gin.Context) {
	// Resolve access list first to get the internal ID
	acl, err := h.resolveAccessList(c.Param("id"))
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	if h.refuseKeyOnManagementList(c, acl.ID) {
		return
	}

	if err := h.service.Delete(acl.ID); err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		if err == services.ErrAccessListManagementInUse {
			c.JSON(http.StatusConflict, gin.H{"error": "access list is used by Charon's own interface", "error_code": "access_list_in_use"})
			return
		}
		if err == services.ErrAccessListInUse {
			c.JSON(http.StatusConflict, gin.H{"error": "access list is in use by proxy hosts"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "access list deleted"})
}

// TestIP handles POST /api/v1/access-lists/:id/test
func (h *AccessListHandler) TestIP(c *gin.Context) {
	// Resolve access list first to get the internal ID
	acl, err := h.resolveAccessList(c.Param("id"))
	if err != nil {
		if err == services.ErrAccessListNotFound {
			c.JSON(http.StatusNotFound, gin.H{"error": "access list not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	var req struct {
		IPAddress string `json:"ip_address" binding:"required"`
	}
	if !bindJSON(c, &req) {
		return
	}

	// The tester reports the decision the proxy makes for this address, from the same evaluation the proxy
	// configuration is generated from.
	addr, parseErr := netip.ParseAddr(req.IPAddress)
	if parseErr != nil || addr.Zone() != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid IP address"})
		return
	}
	decision, err := h.service.Evaluate(acl, addr.Unmap(), h.service.AdminWhitelistRanges())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"allowed": decision.Allowed,
		"reason":  accessListDecisionText(decision.Reason),
	})
}

// AccessListSelfCheckResponse is the decision the proxy would make for the caller's current address under an unsaved
// access list draft. reason is one of the services.Reason* identifiers.
type AccessListSelfCheckResponse struct {
	IPAddress      string `json:"ip_address"`
	CountryCode    string `json:"country_code"`
	Allowed        bool   `json:"allowed"`
	AdminExempt    bool   `json:"admin_exempt"`
	GeoIPAvailable bool   `json:"geoip_available"`
	Reason         string `json:"reason"`
}

// SelfCheck handles POST /api/v1/access-lists/self-check. It evaluates the posted draft for the address the caller
// connects from, using the same evaluation as the tester and the proxy. Nothing is saved. Admin only.
func (h *AccessListHandler) SelfCheck(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	var draft models.AccessList
	if err := c.ShouldBindJSON(&draft); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid access list draft"})
		return
	}
	if err := h.service.ValidateDraft(&draft); err != nil {
		respondAccessListSaveError(c, err)
		return
	}
	// Judge the same stored form the save path would write.
	services.NormalizeAccessList(&draft)

	ip, err := netip.ParseAddr(util.CanonicalizeIPForSecurity(c.ClientIP()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}
	decision, err := h.service.Evaluate(&draft, ip.Unmap(), h.service.AdminWhitelistRanges())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return
	}

	c.JSON(http.StatusOK, AccessListSelfCheckResponse{
		IPAddress:      ip.Unmap().String(),
		CountryCode:    decision.CountryCode,
		Allowed:        decision.Allowed,
		AdminExempt:    decision.AdminExempt,
		GeoIPAvailable: decision.GeoIPAvailable,
		Reason:         decision.Reason,
	})
}

// accessListDecisionText returns the sentence the tester shows for a decision reason.
func accessListDecisionText(reason string) string {
	switch reason {
	case services.ReasonListDisabled:
		return "Access list is disabled - all traffic allowed"
	case services.ReasonAdminWhitelisted:
		return "Address is in the admin whitelist"
	case services.ReasonAllowed:
		return "Allowed by access list"
	case services.ReasonGeoIPUnavailable:
		return "GeoIP database not available - country lists are not enforced"
	case services.ReasonCountryNotAllowed:
		return "Blocked by geo whitelist: country is not in the allowed countries"
	case services.ReasonCountryBlocked:
		return "Blocked by geo blacklist: country is in the blocked countries"
	case services.ReasonNoCountry:
		return "No country found for IP"
	case services.ReasonLocalNetwork:
		return "Local network address - allowed by the country allow-list"
	case services.ReasonNotLocalNetwork:
		return "Not a private network IP (RFC1918)"
	case services.ReasonIPNotAllowed:
		return "Not in whitelist"
	case services.ReasonIPBlocked:
		return "Blocked by blacklist rule"
	default:
		return reason
	}
}

// GetTemplates handles GET /api/v1/access-lists/templates
func (h *AccessListHandler) GetTemplates(c *gin.Context) {
	templates := h.service.GetTemplates()
	c.JSON(http.StatusOK, templates)
}

// refuseKeyOnManagementList answers 403 session_required when an API key caller names a list that protects Charon's own
// interface. Such a list is changed or removed only by a signed-in session. It reports whether the request was refused.
func (h *AccessListHandler) refuseKeyOnManagementList(c *gin.Context, id uint) bool {
	if middleware.CallerCredential(c) != middleware.CredentialAPIKey {
		return false
	}
	managed, err := h.service.ManagementUses(id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
		return true
	}
	if !managed {
		return false
	}
	middleware.RefuseAPIKeyCaller(c)
	return true
}

// guardListEdit judges an edit to the list with id before it is saved. It returns false when the edit was refused
// and the response written.
func (h *AccessListHandler) guardListEdit(c *gin.Context, id uint, updates *models.AccessList) bool {
	proposed, err := h.service.ProposedUpdate(id, updates)
	if err != nil {
		return true // the save reports the same error with its own answer
	}
	guard := newManagementGuard(h.db, h.aclMode, h.service.GetGeoIPService())
	st, err := guard.current(callerAddress(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to check management access"})
		return false
	}
	st.override = proposed
	return !guard.refuses(c, st)
}
