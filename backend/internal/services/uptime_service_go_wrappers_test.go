package services

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// GoCheckMonitor runs the check on a tracked goroutine, so Close waits for its heartbeat to be written.
func TestUptimeService_GoCheckMonitorRunsTheCheckBeforeClose(t *testing.T) {
	db := setupUptimeTestDB(t)
	host := models.UptimeHost{Host: "127.0.0.1", Name: "h", Status: "up"}
	require.NoError(t, db.Create(&host).Error)
	monitor := models.UptimeMonitor{
		ID: uuid.NewString(), UptimeHostID: &host.ID, Name: "m", Type: "tcp",
		URL: "127.0.0.1:9", Enabled: true,
	}
	require.NoError(t, db.Create(&monitor).Error)

	svc := NewUptimeService(db, nil)
	svc.GoCheckMonitor(monitor)
	svc.Close()

	var beats int64
	require.NoError(t, db.Model(&models.UptimeHeartbeat{}).Where("monitor_id = ?", monitor.ID).Count(&beats).Error)
	assert.Positive(t, beats, "the tracked check must have written a heartbeat before Close returned")
}

// GoSyncAndCheckForHost runs the host sync on a tracked goroutine, so Close waits for it to create the monitor.
func TestUptimeService_GoSyncAndCheckForHostRunsTheSyncBeforeClose(t *testing.T) {
	db := setupUptimeTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}))
	proxy := models.ProxyHost{
		UUID: uuid.NewString(), Name: "web", DomainNames: "web.example.com",
		ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 8080, Enabled: true,
	}
	require.NoError(t, db.Create(&proxy).Error)

	svc := NewUptimeService(db, nil)
	svc.GoSyncAndCheckForHost(proxy.ID)
	svc.Close()

	var monitors int64
	require.NoError(t, db.Model(&models.UptimeMonitor{}).Where("proxy_host_id = ?", proxy.ID).Count(&monitors).Error)
	assert.Positive(t, monitors, "the tracked sync must have created the host's monitor before Close returned")
}
