package crowdsec

import (
	"context"
	"encoding/json"
	"github.com/styxworks/charon/backend/internal/testutil"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// openEnrollKeyDB opens a file-backed database with the enrollment table.
func openEnrollKeyDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, _ := testutil.OpenFileDB(t)
	require.NoError(t, db.AutoMigrate(&models.CrowdsecConsoleEnrollment{}))
	return db
}

func TestClearStoredEnrollKeys_ClearsOnceAndCounts(t *testing.T) {
	db := openEnrollKeyDB(t)
	require.NoError(t, db.Create(&models.CrowdsecConsoleEnrollment{UUID: "enroll-1", Status: consoleStatusPendingAcceptance, LegacyEnrollKey: "stored-copy"}).Error)
	require.NoError(t, db.Create(&models.CrowdsecConsoleEnrollment{UUID: "enroll-2", Status: consoleStatusNotEnrolled}).Error)

	cleared, err := ClearStoredEnrollKeys(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, int64(1), cleared)

	var rec models.CrowdsecConsoleEnrollment
	require.NoError(t, db.Where("uuid = ?", "enroll-1").First(&rec).Error)
	assert.Empty(t, rec.LegacyEnrollKey)
	assert.Equal(t, consoleStatusPendingAcceptance, rec.Status, "the enrollment itself is kept")

	again, err := ClearStoredEnrollKeys(context.Background(), db)
	require.NoError(t, err)
	assert.Equal(t, int64(0), again, "a later start finds nothing to clear")
}

func TestClearStoredEnrollKeys_MissingTableReturnsError(t *testing.T) {
	db, _ := testutil.OpenFileDB(t)

	_, err := ClearStoredEnrollKeys(context.Background(), db)
	assert.Error(t, err, "the caller logs the failure and start-up continues")
}

func TestConsoleEnrollmentStatus_JSONHasNoKeyPresent(t *testing.T) {
	raw, err := json.Marshal(ConsoleEnrollmentStatus{Status: consoleStatusPendingAcceptance, AgentName: "agent"})
	require.NoError(t, err)
	assert.False(t, strings.Contains(string(raw), "key_present"))
}
