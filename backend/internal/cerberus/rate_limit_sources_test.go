package cerberus

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
)

// securityConfigFromEnv runs the real config.Load path with the given rate limit environment. Every
// CERBERUS_ alias is blanked so a variable set on the host cannot leak into the case.
func securityConfigFromEnv(t *testing.T, env map[string]string) config.SecurityConfig {
	t.Helper()
	tempDir := t.TempDir()
	t.Setenv("CHARON_DB_PATH", filepath.Join(tempDir, "charon.db"))
	t.Setenv("CHARON_CADDY_CONFIG_DIR", filepath.Join(tempDir, "caddy"))
	t.Setenv("CHARON_IMPORT_DIR", filepath.Join(tempDir, "imports"))
	for _, name := range []string{
		"CERBERUS_SECURITY_RATELIMIT_REQUESTS", "CERBERUS_SECURITY_RATELIMIT_WINDOW", "CERBERUS_SECURITY_RATELIMIT_BURST",
	} {
		t.Setenv(name, "")
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	cfg, err := config.Load()
	require.NoError(t, err)
	return cfg.Security
}

func TestEffectiveAPIRateLimit_SourcesFromConfigLoad(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		settings map[string]string
		want     APIRateLimitBudget
	}{
		{
			name: "nothing set uses built-in defaults",
			want: APIRateLimitBudget{
				Requests: 100, WindowSec: 60, Burst: 20,
				Sources: APIRateLimitSources{Requests: "default", WindowSec: "default", Burst: "default"},
			},
		},
		{
			name: "valid environment values are reported as environment",
			env: map[string]string{
				"CHARON_SECURITY_RATELIMIT_REQUESTS": "50",
				"CHARON_SECURITY_RATELIMIT_WINDOW":   "30",
				"CHARON_SECURITY_RATELIMIT_BURST":    "5",
			},
			want: APIRateLimitBudget{
				Requests: 50, WindowSec: 30, Burst: 5,
				Sources: APIRateLimitSources{Requests: "environment", WindowSec: "environment", Burst: "environment"},
			},
		},
		{
			name: "invalid or non-positive environment values fall back to default",
			env: map[string]string{
				"CHARON_SECURITY_RATELIMIT_REQUESTS": "abc",
				"CHARON_SECURITY_RATELIMIT_WINDOW":   "0",
				"CHARON_SECURITY_RATELIMIT_BURST":    "-3",
			},
			want: APIRateLimitBudget{
				Requests: 100, WindowSec: 60, Burst: 20,
				Sources: APIRateLimitSources{Requests: "default", WindowSec: "default", Burst: "default"},
			},
		},
		{
			name: "a saved setting overrides the environment",
			env:  map[string]string{"CHARON_SECURITY_RATELIMIT_REQUESTS": "50"},
			settings: map[string]string{
				models.SecurityRateLimitRequestsSettingKey: "120",
			},
			want: APIRateLimitBudget{
				Requests: 120, WindowSec: 60, Burst: 20,
				Sources: APIRateLimitSources{Requests: "setting", WindowSec: "default", Burst: "default"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupRateLimitTestDB(t)
			for key, value := range tc.settings {
				require.NoError(t, db.Create(&models.Setting{Key: key, Value: value}).Error)
			}
			cerb := New(securityConfigFromEnv(t, tc.env), db)
			assert.Equal(t, tc.want, cerb.EffectiveAPIRateLimit())
		})
	}
}

func TestEffectiveAPIRateLimit_ClearedSettingFallsBackToEnvironment(t *testing.T) {
	db := setupRateLimitTestDB(t)
	require.NoError(t, db.Create(&models.Setting{Key: models.SecurityRateLimitBurstSettingKey, Value: "7"}).Error)
	cerb := New(securityConfigFromEnv(t, map[string]string{"CHARON_SECURITY_RATELIMIT_BURST": "9"}), db)
	assert.Equal(t, "setting", cerb.EffectiveAPIRateLimit().Sources.Burst)

	require.NoError(t, db.Where("key = ?", models.SecurityRateLimitBurstSettingKey).Delete(&models.Setting{}).Error)
	cerb.InvalidateCache()
	budget := cerb.EffectiveAPIRateLimit()
	assert.Equal(t, 9, budget.Burst)
	assert.Equal(t, "environment", budget.Sources.Burst)
}
