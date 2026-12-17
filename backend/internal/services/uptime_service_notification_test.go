package services

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

func TestUptimeService_sendRecoveryNotification(t *testing.T) {
	t.Parallel()

	db := testutil.OpenMemoryDB(t)
	require.NoError(t, db.AutoMigrate(&models.Notification{}, &models.NotificationProvider{}))

	ns := NewNotificationService(db, nil)
	svc := NewUptimeService(db, ns)

	monitor := models.UptimeMonitor{Name: "API Server", URL: "https://api.example.com"}

	svc.sendRecoveryNotification(monitor, "5m")

	var notifications []models.Notification
	require.NoError(t, db.Find(&notifications).Error)

	require.Len(t, notifications, 1)
	assert.Contains(t, notifications[0].Title, "API Server")
	assert.Contains(t, notifications[0].Message, "Downtime: 5m")
	assert.Equal(t, models.NotificationTypeSuccess, notifications[0].Type)
}
