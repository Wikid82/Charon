package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/cerberus"
	"github.com/styxworks/charon/backend/internal/logger"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// codeInvalidAPIRateLimit is the error_code of a rejected management API budget.
const codeInvalidAPIRateLimit = "invalid_rate_limit_setting"

// apiRateLimitRuntime is the part of Cerberus the management API budget needs.
type apiRateLimitRuntime interface {
	EffectiveAPIRateLimit() cerberus.APIRateLimitBudget
	RateLimitEnabled() bool
	InvalidateCache()
}

// APIRateLimitHandler reports and saves the management API budget. The budget applies to every /api/v1 call per
// client IP, except the sign-in routes the routes package exempts and admin control-plane calls from a signed-in admin.
type APIRateLimitHandler struct {
	db      *gorm.DB
	runtime apiRateLimitRuntime
}

// NewAPIRateLimitHandler returns a handler over db and the live Cerberus limiter.
func NewAPIRateLimitHandler(db *gorm.DB, runtime apiRateLimitRuntime) *APIRateLimitHandler {
	return &APIRateLimitHandler{db: db, runtime: runtime}
}

// apiRateLimitBoundsResponse holds the inclusive maximum of each budget field.
type apiRateLimitBoundsResponse struct {
	MaxRequests  int `json:"max_requests"`
	MaxWindowSec int `json:"max_window_sec"`
	MaxBurst     int `json:"max_burst"`
}

// apiRateLimitResponse is the budget as the admin card shows it. The budget fields are flattened into the object.
type apiRateLimitResponse struct {
	Enabled bool `json:"enabled"`
	cerberus.APIRateLimitBudget
	Bounds apiRateLimitBoundsResponse `json:"bounds"`
}

// apiRateLimitRequest holds each budget field as raw JSON so an absent field, a null (clear) and a number can be told
// apart. A nil raw message means the field was absent.
type apiRateLimitRequest struct {
	Requests  json.RawMessage `json:"requests"`
	WindowSec json.RawMessage `json:"window_sec"`
	Burst     json.RawMessage `json:"burst"`
}

func (h *APIRateLimitHandler) response() apiRateLimitResponse {
	return apiRateLimitResponse{
		Enabled:            h.runtime.RateLimitEnabled(),
		APIRateLimitBudget: h.runtime.EffectiveAPIRateLimit(),
		Bounds: apiRateLimitBoundsResponse{
			MaxRequests:  services.MaxRateLimitRequests,
			MaxWindowSec: services.MaxRateLimitWindowSec,
			MaxBurst:     services.MaxRateLimitBurst,
		},
	}
}

// Get reports the effective budget, where each value comes from, and the bounds.
func (h *APIRateLimitHandler) Get(c *gin.Context) {
	c.JSON(http.StatusOK, h.response())
}

// Put saves the budget. An absent field is unchanged, null clears it, and a number sets it. The whole body is
// validated before anything is written.
func (h *APIRateLimitHandler) Put(c *gin.Context) {
	var body apiRateLimitRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}

	var update services.APIRateLimitUpdate
	fields := []struct {
		raw    json.RawMessage
		key    string
		target **int
	}{
		{body.Requests, models.SecurityRateLimitRequestsSettingKey, &update.Requests},
		{body.WindowSec, models.SecurityRateLimitWindowSettingKey, &update.WindowSec},
		{body.Burst, models.SecurityRateLimitBurstSettingKey, &update.Burst},
	}
	for _, field := range fields {
		if field.raw == nil {
			continue
		}
		if string(field.raw) == "null" {
			update.Clear = append(update.Clear, field.key)
			continue
		}
		var value int
		if err := json.Unmarshal(field.raw, &value); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":      fmt.Sprintf("%s must be a whole number", field.key),
				"error_code": codeInvalidAPIRateLimit,
			})
			return
		}
		*field.target = &value
	}

	if err := services.SaveAPIRateLimit(h.db, update, auditActor(c)); err != nil {
		if errors.Is(err, services.ErrInvalidAPIRateLimit) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "error_code": codeInvalidAPIRateLimit})
			return
		}
		logger.Log().WithError(err).Error("Failed to save the management API rate limit")
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save the management API limit"})
		return
	}

	h.runtime.InvalidateCache()
	c.JSON(http.StatusOK, h.response())
}
