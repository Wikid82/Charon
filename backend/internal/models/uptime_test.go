package models_test

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestUptimeMonitor_BeforeCreate(t *testing.T) {
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.UptimeMonitor{}))

	monitor := models.UptimeMonitor{
		Name: "Test",
	}
	err := db.Create(&monitor).Error
	require.NoError(t, err)

	assert.NotEmpty(t, monitor.ID)
	assert.Equal(t, "pending", monitor.Status)
}

func TestUptimeHeartbeat_FreshAutoMigrateIndexes(t *testing.T) {
	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.UptimeHeartbeat{}))

	var names []string
	require.NoError(t, db.Raw(
		"SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='uptime_heartbeats'").
		Scan(&names).Error)

	assert.NotContains(t, names, "idx_uptime_heartbeats_monitor_id",
		"bare monitor_id index is redundant with the composites and must not be created")
	assert.Contains(t, names, "idx_heartbeat_lookup")
	assert.Contains(t, names, "idx_uptime_heartbeats_created_at")
}
