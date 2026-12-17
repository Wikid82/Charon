package services

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestRemoveCreated_RemovesACopyWithItsRowsAndKeepsTheSource (B-T16) checks the rollback of a refused duplicate: the
// copy's locations, icon, permission rows and monitor go with the host, and the source's rows stay.
func TestRemoveCreated_RemovesACopyWithItsRowsAndKeepsTheSource(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, func(h *models.ProxyHost) {
		h.Locations = []models.Location{{UUID: uuid.NewString(), Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
	})
	require.NoError(t, db.Create(&models.ProxyHostIcon{UUID: uuid.NewString(), ProxyHostID: src.ID, Source: models.IconSourceEmoji, Emoji: "🙂"}).Error)
	users := dupSeedUsers(t, db, 1)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
	svc := NewProxyHostService(db)

	snap, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	require.NoError(t, err)
	copyID := snap.Host.ID
	require.NoError(t, db.Create(&models.UptimeMonitor{ID: uuid.NewString(), ProxyHostID: &copyID, Name: "copy"}).Error)
	require.NotEmpty(t, dupReadAll(t, db, copyID))
	sourceBefore := dupReadAll(t, db, src.ID)

	require.NoError(t, svc.RemoveCreated(snap))

	var hosts, locations, icons, perms, monitors int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", copyID).Count(&hosts).Error)
	require.NoError(t, db.Model(&models.Location{}).Where("proxy_host_id = ?", copyID).Count(&locations).Error)
	require.NoError(t, db.Model(&models.ProxyHostIcon{}).Where("proxy_host_id = ?", copyID).Count(&icons).Error)
	require.NoError(t, db.Model(&models.UserPermittedHost{}).Where("proxy_host_id = ?", copyID).Count(&perms).Error)
	require.NoError(t, db.Model(&models.UptimeMonitor{}).Where("proxy_host_id = ?", copyID).Count(&monitors).Error)
	assert.Zero(t, hosts)
	assert.Zero(t, locations)
	assert.Zero(t, icons)
	assert.Zero(t, perms)
	assert.Zero(t, monitors)

	assert.Equal(t, sourceBefore, dupReadAll(t, db, src.ID), "the source keeps its row, locations, icon and permissions")
}

// TestRemoveCreated_EditedCopyIsKept (B-T16) checks that a copy changed after the duplicate is not removed.
func TestRemoveCreated_EditedCopyIsKept(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	users := dupSeedUsers(t, db, 1)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
	svc := NewProxyHostService(db)

	snap, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	require.NoError(t, err)
	copyBefore := dupReadAll(t, db, snap.Host.ID)

	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", snap.Host.ID).Update("domain_names", "edited.example.com").Error)

	err = svc.RemoveCreated(snap)
	assert.ErrorIs(t, err, ErrRestoreSuperseded)
	assert.NotEqual(t, copyBefore, dupReadAll(t, db, snap.Host.ID))
	var perms int64
	require.NoError(t, db.Model(&models.UserPermittedHost{}).Where("proxy_host_id = ?", snap.Host.ID).Count(&perms).Error)
	assert.EqualValues(t, 1, perms, "a superseded removal leaves the copy and its permission rows")
}
