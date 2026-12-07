package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthRateLimitConfig_APIKeyDefaults(t *testing.T) {
	clearAuthRateLimitEnv(t)
	t.Setenv(EnvAuthRateLimitScriptRequests, "")
	t.Setenv(EnvAuthRateLimitScriptWindow, "")

	raw, warnings := loadAuthRateLimitConfig()
	assert.Empty(t, warnings)
	norm, _ := raw.Normalize()
	assert.Equal(t, 600, norm.ScriptRequests)
	assert.Equal(t, 60, norm.ScriptWindowSec)
}

func TestLoadAuthRateLimitConfig_APIKeyOverrides(t *testing.T) {
	clearAuthRateLimitEnv(t)
	t.Setenv(EnvAuthRateLimitScriptRequests, "50")
	t.Setenv(EnvAuthRateLimitScriptWindow, " 30 ")

	raw, warnings := loadAuthRateLimitConfig()
	assert.Empty(t, warnings)
	norm, warnings := raw.Normalize()
	assert.Empty(t, warnings)
	assert.Equal(t, 50, norm.ScriptRequests)
	assert.Equal(t, 30, norm.ScriptWindowSec)
}

func TestLoadAuthRateLimitConfig_APIKeyMalformedFallsBackWithWarning(t *testing.T) {
	cases := []struct {
		envVar string
		value  string
		check  func(AuthRateLimitConfig) int
		want   int
	}{
		{EnvAuthRateLimitScriptRequests, "0", func(c AuthRateLimitConfig) int { return c.ScriptRequests }, DefaultAuthScriptRequests},
		{EnvAuthRateLimitScriptWindow, "soon", func(c AuthRateLimitConfig) int { return c.ScriptWindowSec }, DefaultAuthScriptWindowSec},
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
	low, warnings := AuthRateLimitConfig{ScriptRequests: -1, ScriptWindowSec: 0}.Normalize()
	assert.Equal(t, DefaultAuthScriptRequests, low.ScriptRequests)
	assert.Equal(t, DefaultAuthScriptWindowSec, low.ScriptWindowSec)
	assert.Len(t, warnings, 1, "a malformed request count warns; an unset window does not")

	high, warnings := AuthRateLimitConfig{ScriptRequests: MaxAuthRateLimitRequests + 1, ScriptWindowSec: MaxAuthRateLimitWindowSec + 1}.Normalize()
	assert.Equal(t, DefaultAuthScriptRequests, high.ScriptRequests)
	assert.Equal(t, DefaultAuthScriptWindowSec, high.ScriptWindowSec)
	assert.Len(t, warnings, 2)
}
