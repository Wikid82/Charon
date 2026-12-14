package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setRateLimitBaseEnv points Load at a temporary database and directories, so the rate limit variables are the only
// variables under test.
func setRateLimitBaseEnv(t *testing.T) {
	t.Helper()
	tempDir := t.TempDir()
	t.Setenv("CHARON_DB_PATH", filepath.Join(tempDir, "test.db"))
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(tempDir, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(tempDir, "imports"))
}

// TestLoad_APIRateLimitEnvNamesCerberusWinsOverCharon sets both the CERBERUS_ and CHARON_ names. The CERBERUS_ name is
// read first, so its values win for each field, and the CHARON_ values apply only where no CERBERUS_ value is set.
func TestLoad_APIRateLimitEnvNamesCerberusWinsOverCharon(t *testing.T) {
	setRateLimitBaseEnv(t)
	t.Setenv("CERBERUS_SECURITY_RATELIMIT_MODE", "enabled")
	t.Setenv("CHARON_SECURITY_RATELIMIT_MODE", "disabled")
	t.Setenv("CERBERUS_SECURITY_RATELIMIT_REQUESTS", "7")
	t.Setenv("CHARON_SECURITY_RATELIMIT_REQUESTS", "9")
	t.Setenv("CERBERUS_SECURITY_RATELIMIT_WINDOW", "60")
	t.Setenv("CHARON_SECURITY_RATELIMIT_WINDOW", "120")
	t.Setenv("CERBERUS_SECURITY_RATELIMIT_BURST", "")
	t.Setenv("CHARON_SECURITY_RATELIMIT_BURST", "3")

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, "enabled", cfg.Security.RateLimitMode)
	assert.Equal(t, 7, cfg.Security.RateLimitRequests)
	assert.Equal(t, 60, cfg.Security.RateLimitWindowSec)
	assert.Equal(t, 3, cfg.Security.RateLimitBurst, "an empty CERBERUS_ value falls through to CHARON_")
}

// TestLoad_APIRateLimitCharonNamesAlone reads the CHARON_ names when no CERBERUS_ name is set.
func TestLoad_APIRateLimitCharonNamesAlone(t *testing.T) {
	setRateLimitBaseEnv(t)
	t.Setenv("CHARON_SECURITY_RATELIMIT_MODE", "enabled")
	t.Setenv("CHARON_SECURITY_RATELIMIT_REQUESTS", "11")
	t.Setenv("CHARON_SECURITY_RATELIMIT_WINDOW", "30")
	t.Setenv("CHARON_SECURITY_RATELIMIT_BURST", "4")

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, "enabled", cfg.Security.RateLimitMode)
	assert.Equal(t, 11, cfg.Security.RateLimitRequests)
	assert.Equal(t, 30, cfg.Security.RateLimitWindowSec)
	assert.Equal(t, 4, cfg.Security.RateLimitBurst)
}
