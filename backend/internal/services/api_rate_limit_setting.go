package services

import (
	"fmt"
	"strconv"
	"strings"
)

// Setting keys for the opt-in API rate limit. The limiter reads them at request time; writes are checked here.
const (
	apiRateLimitRequestsKey = "security.rate_limit.requests"
	apiRateLimitWindowKey   = "security.rate_limit.window"
	apiRateLimitBurstKey    = "security.rate_limit.burst"
)

// apiRateLimitBounds maps each API rate limit key to its inclusive maximum. The minimum is always 1.
var apiRateLimitBounds = map[string]int{
	apiRateLimitRequestsKey: MaxRateLimitRequests,
	apiRateLimitWindowKey:   MaxRateLimitWindowSec,
	apiRateLimitBurstKey:    MaxRateLimitBurst,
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
