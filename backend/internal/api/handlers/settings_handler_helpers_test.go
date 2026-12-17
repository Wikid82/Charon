package handlers

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestFlattenConfig_NestedAndScalars(t *testing.T) {
	result := map[string]string{}
	input := map[string]interface{}{
		"security": map[string]interface{}{
			"acl": map[string]interface{}{
				"enabled": true,
			},
			"admin_whitelist": "192.0.2.0/24",
		},
		"port": 8080,
	}

	flattenConfig(input, "", result)

	require.Equal(t, "true", result["security.acl.enabled"])
	require.Equal(t, "192.0.2.0/24", result["security.admin_whitelist"])
	require.Equal(t, "8080", result["port"])
}

func TestEnableSecurityFramework_WithDB(t *testing.T) {
	db := OpenTestDBWithMigrations(t)

	require.NoError(t, models.EnableSecurityFramework(db))

	var cfg models.SecurityConfig
	require.NoError(t, db.Where("name = ?", "default").First(&cfg).Error)
	require.True(t, cfg.Enabled)

	cfg.Enabled = false
	require.NoError(t, db.Save(&cfg).Error)
	require.NoError(t, models.EnableSecurityFramework(db))
	require.NoError(t, db.Where("name = ?", "default").First(&cfg).Error)
	require.True(t, cfg.Enabled)
}

func TestSettingsHandler_SyncAdminWhitelist(t *testing.T) {
	db := OpenTestDBWithMigrations(t)
	require.NoError(t, syncAdminWhitelistTx(db, "test-actor", "198.51.100.0/24"))

	var cfg models.SecurityConfig
	require.NoError(t, db.Where("name = ?", "default").First(&cfg).Error)
	require.Equal(t, "198.51.100.0/24", cfg.AdminWhitelist)

	require.NoError(t, syncAdminWhitelistTx(db, "test-actor", "203.0.113.0/24"))
	require.NoError(t, db.Where("name = ?", "default").First(&cfg).Error)
	require.Equal(t, "203.0.113.0/24", cfg.AdminWhitelist)
}
