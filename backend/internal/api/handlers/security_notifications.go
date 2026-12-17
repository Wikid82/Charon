package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/styxworks/charon/backend/internal/services"
)

// SecurityNotificationServiceInterface reports which security event kinds are sent.
type SecurityNotificationServiceInterface interface {
	SecurityNotificationSummary() (*services.SecurityNotificationSummary, error)
}

// SecurityNotificationHandler handles notification settings endpoints.
type SecurityNotificationHandler struct {
	service SecurityNotificationServiceInterface
}

// NewSecurityNotificationHandler creates a new handler instance.
func NewSecurityNotificationHandler(service SecurityNotificationServiceInterface) *SecurityNotificationHandler {
	return &SecurityNotificationHandler{service: service}
}

// GetSettings reports which security event kinds are sent. The body is the same for every role that may call it.
func (h *SecurityNotificationHandler) GetSettings(c *gin.Context) {
	summary, err := h.service.SecurityNotificationSummary()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve settings"})
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (h *SecurityNotificationHandler) DeprecatedGetSettings(c *gin.Context) {
	c.Header("X-Charon-Deprecated", "true")
	c.Header("X-Charon-Canonical-Endpoint", "/api/v1/notifications/settings/security")
	h.GetSettings(c)
}

// UpdateSettings is deprecated and returns 410 Gone (R6).
// Security settings must now be managed via provider Notification Events.
func (h *SecurityNotificationHandler) UpdateSettings(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	c.JSON(http.StatusGone, gin.H{
		"error":   "legacy_security_settings_deprecated",
		"message": "Use provider Notification Events.",
		"code":    "LEGACY_SECURITY_SETTINGS_DEPRECATED",
	})
}

func (h *SecurityNotificationHandler) DeprecatedUpdateSettings(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	c.JSON(http.StatusGone, gin.H{
		"error":   "legacy_security_settings_deprecated",
		"message": "Use provider Notification Events.",
		"code":    "LEGACY_SECURITY_SETTINGS_DEPRECATED",
	})
}
