package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// A failed monitor sync after a remote server update is logged in the background. The update itself still succeeds
// and the linked monitor keeps its previous state.
func TestRemoteServerHandler_Update_FailedMonitorSyncDoesNotFailTheUpdate(t *testing.T) {
	r, db := remoteServerUptimeRouter(t, true)
	srv := createRemoteServer(t, r, db, map[string]any{
		"name": "edge", "host": "127.0.0.1", "port": 1, "connection_type": "direct", "enabled": true,
	})
	require.Eventually(t, func() bool {
		var c int64
		db.Model(&models.UptimeMonitor{}).Where("remote_server_id = ?", srv.ID).Count(&c)
		return c == 1
	}, 15*time.Second, 25*time.Millisecond)

	// The sync saves the linked monitor. Failing that save makes the sync return an error.
	var attempts atomic.Int32
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_monitor_sync", func(tx *gorm.DB) {
		if tx.Statement.Table == "uptime_monitors" {
			attempts.Add(1)
			_ = tx.AddError(errors.New("injected monitor save failure"))
		}
	}))

	payload := map[string]any{"name": "edge-renamed", "host": "127.0.0.1", "port": 2, "connection_type": "direct", "enabled": true}
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPut, "/api/v1/remote-servers/"+srv.UUID, bytes.NewBuffer(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Eventually(t, func() bool { return attempts.Load() > 0 }, 15*time.Second, 25*time.Millisecond,
		"the update should attempt the monitor sync")
	require.NoError(t, db.Callback().Update().Remove("test:fail_monitor_sync"))

	var mon models.UptimeMonitor
	require.NoError(t, db.Where("remote_server_id = ?", srv.ID).First(&mon).Error)
	assert.Equal(t, "edge", mon.Name, "a failed sync must not rename the monitor")
}
