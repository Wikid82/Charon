package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateAPIRateLimitSetting(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		value   string
		wantErr bool
	}{
		{"requests not a number", "security.rate_limit.requests", "abc", true},
		{"requests zero", "security.rate_limit.requests", "0", true},
		{"requests negative", "security.rate_limit.requests", "-1", true},
		{"requests above maximum", "security.rate_limit.requests", "100001", true},
		{"requests at maximum", "security.rate_limit.requests", "100000", false},
		{"requests unset", "security.rate_limit.requests", "", false},
		{"requests valid", "security.rate_limit.requests", "100", false},
		{"window above maximum", "security.rate_limit.window", "86401", true},
		{"window at maximum", "security.rate_limit.window", "86400", false},
		{"window zero", "security.rate_limit.window", "0", true},
		{"burst above maximum", "security.rate_limit.burst", "10001", true},
		{"burst at maximum", "security.rate_limit.burst", "10000", false},
		{"burst not a number", "security.rate_limit.burst", "many", true},
		{"other keys are not checked", "security.rate_limit.enabled", "anything", false},
		{"unrelated key", "uptime.interval", "0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateAPIRateLimitSetting(tc.key, tc.value)
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
