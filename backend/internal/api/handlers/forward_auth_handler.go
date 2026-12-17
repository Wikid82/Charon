package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/services"
)

// Error codes of the sign-in gateway settings endpoint (GET and PUT /api/v1/security/forward-auth).
const (
	codeInvalidCookieDomain   = "invalid_cookie_domain"
	codeForwardAuthHostsOn    = "forward_auth_hosts_enabled"
	codeForwardAuthDomainDiff = "forward_auth_domain_mismatch"
)

// ForwardAuthHandler serves the sign-in gateway settings: the cookie domain and the readiness report.
type ForwardAuthHandler struct {
	service *services.ForwardAuthService
	// caddyManager re-applies the proxy configuration when the cookie domain changes, because readiness decides which
	// gateway hosts get the check. Nil applies nothing.
	caddyManager CaddyConfigManager
}

// NewForwardAuthHandler creates the settings handler. caddyManager is applied after every cookie domain change.
func NewForwardAuthHandler(service *services.ForwardAuthService, caddyManager CaddyConfigManager) *ForwardAuthHandler {
	return &ForwardAuthHandler{service: service, caddyManager: caddyManager}
}

// forwardAuthSettingsRequest is the PUT body. The field is a pointer so a missing field is refused rather than read
// as an empty domain, which would clear the setting.
type forwardAuthSettingsRequest struct {
	CookieDomain *string `json:"cookie_domain"`
}

// Get reports the gateway settings and readiness.
func (h *ForwardAuthHandler) Get(c *gin.Context) {
	status, err := h.service.Status()
	if err != nil {
		respondInternalError(c, "Could not load the sign-in gateway settings.", err)
		return
	}
	c.JSON(http.StatusOK, status)
}

// Put saves the cookie domain. An empty value clears it. The proxy configuration is re-applied so the readiness change
// reaches Caddy; a refused apply restores the previous cookie domain and answers 500.
func (h *ForwardAuthHandler) Put(c *gin.Context) {
	var req forwardAuthSettingsRequest
	if !bindJSON(c, &req) {
		return
	}
	if req.CookieDomain == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cookie_domain is required", "error_code": codeInvalidCookieDomain})
		return
	}
	previous, err := h.service.Status()
	if err != nil {
		respondInternalError(c, "Could not save the sign-in gateway settings.", err)
		return
	}
	status, err := h.service.SetCookieDomain(*req.CookieDomain)
	if err != nil {
		respondForwardAuthSettingsError(c, err)
		return
	}
	if applyErr := applyOrRestore(c.Request.Context(), h.caddyManager, func() error {
		_, restoreErr := h.service.SetCookieDomain(previous.CookieDomain)
		return restoreErr
	}); applyErr != nil {
		respondProxyApplyFailed(c, applyErr, nil)
		return
	}
	c.JSON(http.StatusOK, status)
}

// respondForwardAuthSettingsError maps a settings refusal to its status and error_code. Anything else is internal.
func respondForwardAuthSettingsError(c *gin.Context, err error) {
	var mismatch *services.ForwardAuthDomainMismatchError
	switch {
	case errors.Is(err, services.ErrInvalidCookieDomain):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "error_code": codeInvalidCookieDomain})
	case errors.Is(err, services.ErrForwardAuthHostsEnabled):
		c.JSON(http.StatusConflict, gin.H{
			"error":      "Turn off Require Charon sign-in on every proxy host before clearing the cookie domain.",
			"error_code": codeForwardAuthHostsOn,
		})
	case errors.As(err, &mismatch):
		c.JSON(http.StatusConflict, gin.H{
			"error":      "Proxy hosts with the sign-in gateway on must be under the cookie domain.",
			"error_code": codeForwardAuthDomainDiff,
			"hosts":      mismatch.Hosts,
		})
	default:
		respondInternalError(c, "Could not save the sign-in gateway settings.", err)
	}
}

// respondForwardAuthRefused answers a proxy host write refused by the sign-in gateway prerequisites: 400 with the
// stable error_code. It reports false for any other error.
func respondForwardAuthRefused(c *gin.Context, err error) bool {
	var refused *services.ForwardAuthRefusedError
	if !errors.As(err, &refused) {
		return false
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": refused.Message, "error_code": refused.Code})
	return true
}
