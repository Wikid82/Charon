package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthRateLimitConfig_APIKeyDefaults(t *testing.T) {
	clearAuthRateLimitEnv(t)
	t.Setenv(EnvAuthRateLimitAPIKeyRequests, "")
	t.Setenv(EnvAuthRateLimitAPIKeyWindow, "")

	raw, warnings := loadAuthRateLimitConfig()
	assert.Empty(t, warnings)
	norm, _ := raw.Normalize()
	assert.Equal(t, 600, norm.APIKeyRequests)
	assert.Equal(t, 60, norm.APIKeyWindowSec)
}

func TestLoadAuthRateLimitConfig_APIKeyOverrides(t *testing.T) {
	clearAuthRateLimitEnv(t)
	t.Setenv(EnvAuthRateLimitAPIKeyRequests, "50")
	t.Setenv(EnvAuthRateLimitAPIKeyWindow, " 30 ")

	raw, warnings := loadAuthRateLimitConfig()
	assert.Empty(t, warnings)
	norm, warnings := raw.Normalize()
	assert.Empty(t, warnings)
	assert.Equal(t, 50, norm.APIKeyRequests)
	assert.Equal(t, 30, norm.APIKeyWindowSec)
}

func TestLoadAuthRateLimitConfig_APIKeyMalformedFallsBackWithWarning(t *testing.T) {
	cases := []struct {
		envVar string
		value  string
		check  func(AuthRateLimitConfig) int
		want   int
	}{
		{EnvAuthRateLimitAPIKeyRequests, "0", func(c AuthRateLimitConfig) int { return c.APIKeyRequests }, DefaultAuthAPIKeyRequests},
		{EnvAuthRateLimitAPIKeyWindow, "soon", func(c AuthRateLimitConfig) int { return c.APIKeyWindowSec }, DefaultAuthAPIKeyWindowSec},
	}
	for _, tc := range cases {
		t.Run(tc.envVar, func(t *testing.T) {
			clearAuthRateLimitEnv(t)
			t.Setenv(tc.envVar, tc.value)

			raw, _ := loadAuthRateLimitConfig()
			norm, warnings := raw.Normalize()
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], tc.envVar)
			assert.Equal(t, tc.want, tc.check(norm), "never a burst of 0 and never unlimited")
		})
	}
}

func TestAuthRateLimitConfig_APIKeyBounds(t *testing.T) {
	low, warnings := AuthRateLimitConfig{APIKeyRequests: -1, APIKeyWindowSec: 0}.Normalize()
	assert.Equal(t, DefaultAuthAPIKeyRequests, low.APIKeyRequests)
	assert.Equal(t, DefaultAuthAPIKeyWindowSec, low.APIKeyWindowSec)
	assert.Len(t, warnings, 1, "a malformed request count warns; an unset window does not")

	high, warnings := AuthRateLimitConfig{APIKeyRequests: MaxAuthRateLimitRequests + 1, APIKeyWindowSec: MaxAuthRateLimitWindowSec + 1}.Normalize()
	assert.Equal(t, DefaultAuthAPIKeyRequests, high.APIKeyRequests)
	assert.Equal(t, DefaultAuthAPIKeyWindowSec, high.APIKeyWindowSec)
	assert.Len(t, warnings, 2)
}
