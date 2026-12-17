package services

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// ErrInvalidAPIRateLimit is returned by SaveAPIRateLimit when a value is out of bounds, a key is unknown, or a key is
// both set and cleared. Nothing is written when it is returned.
var ErrInvalidAPIRateLimit = errors.New("invalid API rate limit setting")

// apiRateLimitAuditAction is the audit action recorded for each saved budget.
const apiRateLimitAuditAction = "update_api_rate_limit"

// apiRateLimitBounds maps each API rate limit key to its inclusive maximum. The minimum is always 1.
var apiRateLimitBounds = map[string]int{
	models.SecurityRateLimitRequestsSettingKey: MaxRateLimitRequests,
	models.SecurityRateLimitWindowSettingKey:   MaxRateLimitWindowSec,
	models.SecurityRateLimitBurstSettingKey:    MaxRateLimitBurst,
}

// ValidateAPIRateLimitSetting checks a write to one API rate limit key. An empty value means "unset" and is allowed.
// Keys outside the API rate limit are not checked and return nil.
func ValidateAPIRateLimitSetting(key, value string) error {
	maxValue, ok := apiRateLimitBounds[key]
	if !ok || value == "" {
		return nil
	}

	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s must be an integer between 1 and %d", key, maxValue)
	}
	if n < 1 || n > maxValue {
		return fmt.Errorf("%s must be between 1 and %d", key, maxValue)
	}
	return nil
}

// APIRateLimitUpdate is one save of the management API budget. A nil value leaves its key as it is. Clear lists the
// keys whose setting is deleted, so the environment or the built-in default applies again.
type APIRateLimitUpdate struct {
	Requests  *int
	WindowSec *int
	Burst     *int
	Clear     []string
}

// SaveAPIRateLimit validates the whole update, then writes it in one write-locked transaction together with an audit
// entry for actor. Validation failures wrap ErrInvalidAPIRateLimit. The caller invalidates the Cerberus cache.
func SaveAPIRateLimit(db *gorm.DB, update APIRateLimitUpdate, actor string) error {
	values := map[string]*int{
		models.SecurityRateLimitRequestsSettingKey: update.Requests,
		models.SecurityRateLimitWindowSettingKey:   update.WindowSec,
		models.SecurityRateLimitBurstSettingKey:    update.Burst,
	}
	sets := make(map[string]string)
	for key, value := range values {
		if value != nil {
			sets[key] = strconv.Itoa(*value)
		}
	}
	if err := validateAPIRateLimitUpdate(sets, update.Clear); err != nil {
		return err
	}
	if len(sets) == 0 && len(update.Clear) == 0 {
		return nil
	}

	return WithWriteLock(db, &models.Setting{}, func(tx *gorm.DB) error {
		for _, key := range update.Clear {
			if err := tx.Where("key = ?", key).Delete(&models.Setting{}).Error; err != nil {
				return fmt.Errorf("clear %s: %w", key, err)
			}
		}
		for key, value := range sets {
			setting := models.Setting{Key: key, Value: value, Type: "string", Category: "security"}
			if err := tx.Where(models.Setting{Key: key}).Assign(setting).FirstOrCreate(&setting).Error; err != nil {
				return fmt.Errorf("save %s: %w", key, err)
			}
		}
		audit := models.SecurityAudit{
			UUID:          uuid.NewString(),
			Actor:         actor,
			Action:        apiRateLimitAuditAction,
			EventCategory: "security",
			Details:       apiRateLimitAuditDetails(update),
			CreatedAt:     time.Now(),
		}
		if err := tx.Create(&audit).Error; err != nil {
			return fmt.Errorf("write API rate limit audit: %w", err)
		}
		return nil
	})
}

// validateAPIRateLimitUpdate checks every set value and clear key before anything is written.
func validateAPIRateLimitUpdate(sets map[string]string, clears []string) error {
	for key, value := range sets {
		if err := ValidateAPIRateLimitSetting(key, value); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidAPIRateLimit, err)
		}
	}
	for _, key := range clears {
		if _, known := apiRateLimitBounds[key]; !known {
			return fmt.Errorf("%w: %s is not an API rate limit key", ErrInvalidAPIRateLimit, key)
		}
		if _, set := sets[key]; set {
			return fmt.Errorf("%w: %s is both set and cleared", ErrInvalidAPIRateLimit, key)
		}
	}
	return nil
}

// apiRateLimitAuditDetails describes the change in a fixed order. Each field shows its new value, "default" when it is
// cleared, or "unchanged" when it is left alone. The values are numbers, so nothing sensitive is recorded.
func apiRateLimitAuditDetails(update APIRateLimitUpdate) string {
	cleared := make(map[string]bool, len(update.Clear))
	for _, key := range update.Clear {
		cleared[key] = true
	}
	describe := func(name, key string, value *int) string {
		if value != nil {
			return fmt.Sprintf("%s=%d", name, *value)
		}
		if cleared[key] {
			return name + "=default"
		}
		return name + "=unchanged"
	}
	return strings.Join([]string{
		describe("requests", models.SecurityRateLimitRequestsSettingKey, update.Requests),
		describe("window_sec", models.SecurityRateLimitWindowSettingKey, update.WindowSec),
		describe("burst", models.SecurityRateLimitBurstSettingKey, update.Burst),
	}, " ")
}
