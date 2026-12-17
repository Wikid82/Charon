package services

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// enabledLegacyHost stores a proxy host whose forward-auth flag was set before the gateway existed.
func enabledLegacyHost(t *testing.T, db *gorm.DB, uuid string, enabled bool) {
	t.Helper()
	require.NoError(t, db.Create(&models.ProxyHost{
		UUID: uuid, Name: "host " + uuid, DomainNames: uuid + ".example.com", ForwardHost: "up", ForwardPort: 80,
		ForwardAuthEnabled: enabled,
	}).Error)
}

func forwardAuthFlag(t *testing.T, db *gorm.DB, uuid string) bool {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.Where("uuid = ?", uuid).First(&host).Error)
	return host.ForwardAuthEnabled
}

func TestResetLegacyForwardAuthFlags_ResetsAndAuditsChangedHosts(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	enabledLegacyHost(t, db, "one", true)
	enabledLegacyHost(t, db, "two", true)
	enabledLegacyHost(t, db, "off", false)

	changed, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)
	assert.Equal(t, 2, changed)

	assert.False(t, forwardAuthFlag(t, db, "one"))
	assert.False(t, forwardAuthFlag(t, db, "two"))
	assert.False(t, forwardAuthFlag(t, db, "off"))

	var audits []models.SecurityAudit
	require.NoError(t, db.Where("action = ?", ForwardAuthLegacyResetAction).Find(&audits).Error)
	require.Len(t, audits, 2)
	for _, a := range audits {
		assert.Equal(t, "system", a.Actor)
		assert.NotEmpty(t, a.UUID)
		assert.NotEmpty(t, a.ResourceUUID)
	}

	var marker models.Setting
	require.NoError(t, db.Where("key = ?", ForwardAuthLegacyResetMarker).First(&marker).Error)
	assert.Equal(t, "done", marker.Value)
}

func TestResetLegacyForwardAuthFlags_IsIdempotentAfterMarker(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	enabledLegacyHost(t, db, "one", true)

	_, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)

	// An admin enabling the gateway after the reset must not be undone by a second start.
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("uuid = ?", "one").Update("forward_auth_enabled", true).Error)
	changed, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)
	assert.Equal(t, 0, changed)
	assert.True(t, forwardAuthFlag(t, db, "one"))

	var audits int64
	require.NoError(t, db.Model(&models.SecurityAudit{}).Where("action = ?", ForwardAuthLegacyResetAction).Count(&audits).Error)
	assert.Equal(t, int64(1), audits)
}

func TestResetLegacyForwardAuthFlags_RerunsOnRestoredBackupWithoutMarker(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	enabledLegacyHost(t, db, "one", true)
	_, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)

	// A restored older backup carries the flag but not the marker.
	require.NoError(t, db.Where("key = ?", ForwardAuthLegacyResetMarker).Delete(&models.Setting{}).Error)
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("uuid = ?", "one").Update("forward_auth_enabled", true).Error)

	changed, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)
	assert.Equal(t, 1, changed)
	assert.False(t, forwardAuthFlag(t, db, "one"))
}

func TestResetLegacyForwardAuthFlags_NoChangesStillWritesMarker(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	enabledLegacyHost(t, db, "off", false)

	changed, err := ResetLegacyForwardAuthFlags(db)
	require.NoError(t, err)
	assert.Equal(t, 0, changed)

	var marker models.Setting
	require.NoError(t, db.Where("key = ?", ForwardAuthLegacyResetMarker).First(&marker).Error)
}

func TestResetLegacyForwardAuthFlags_FailureIsWrapped(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.SecurityAudit{}))
	enabledLegacyHost(t, db, "one", true)

	_, err := ResetLegacyForwardAuthFlags(db)
	require.Error(t, err)
	// The transaction rolled back: the flag is still set and no marker exists.
	assert.True(t, forwardAuthFlag(t, db, "one"))
	var count int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", ForwardAuthLegacyResetMarker).Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

func TestForwardAuthLegacyResetFixup_RunsTheReset(t *testing.T) {
	t.Parallel()
	db := setupForwardAuthTestDB(t)
	enabledLegacyHost(t, db, "one", true)

	require.NoError(t, ForwardAuthLegacyResetFixup(context.Background(), db))
	assert.False(t, forwardAuthFlag(t, db, "one"))
}
