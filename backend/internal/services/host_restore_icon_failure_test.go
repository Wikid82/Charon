package services

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// setHostEmojiIcon gives host an emoji icon, so a trigger on proxy_host_icons has a row to fire on.
func setHostEmojiIcon(t *testing.T, db *gorm.DB, hostID uint) {
	t.Helper()
	_, err := NewHostIconService(db).Set(hostID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"})
	require.NoError(t, err)
}

// breakIconTable replaces proxy_host_icons with a table that has no proxy_host_id column, so reading a host's icon
// fails the way a storage error would.
func breakIconTable(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Migrator().DropTable(&models.ProxyHostIcon{}))
	require.NoError(t, db.Exec("CREATE TABLE proxy_host_icons (id integer PRIMARY KEY)").Error)
}

func TestProxyHostDeleteSnapshotReportsAFailedIconRead(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "delete-icon-read", "delete-icon-read.example.com")
	breakIconTable(t, db)

	_, err := service.DeleteSnapshot(host.ID)

	assert.ErrorContains(t, err, "read icon of proxy host")
	_, snapErr := service.Snapshot(host.ID)
	assert.NoError(t, snapErr, "the host is still stored after a failed delete")
}

func TestProxyHostDeleteSnapshotReportsAFailedIconDelete(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "delete-icon-del", "delete-icon-del.example.com")
	setHostEmojiIcon(t, db, host.ID)
	refuseOn(t, db, "DELETE", "proxy_host_icons")

	_, err := service.DeleteSnapshot(host.ID)

	assert.ErrorContains(t, err, "delete icon of proxy host")
	_, snapErr := service.Snapshot(host.ID)
	assert.NoError(t, snapErr, "the host is still stored after a failed delete")
}

func TestProxyHostRemoveCreatedReportsAFailedIconDelete(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, written := seedRestoreHost(t, service, "remove-icon-del", "remove-icon-del.example.com")
	setHostEmojiIcon(t, db, host.ID)
	refuseOn(t, db, "DELETE", "proxy_host_icons")

	err := service.RemoveCreated(written)

	assert.ErrorContains(t, err, "delete icon of proxy host")
	_, snapErr := service.Snapshot(host.ID)
	assert.NoError(t, snapErr, "the host is still stored after a failed removal")
}

func TestProxyHostReinsertDeletedReportsIconAndLocationStorageErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind, table, want string
		// strayIcon leaves an icon row for the deleted host id, so the pre-insert icon delete has a row to refuse.
		strayIcon bool
	}{
		{name: "insert-locations", kind: "INSERT", table: "locations", want: "location"},
		{name: "clear-icon", kind: "DELETE", table: "proxy_host_icons", want: "delete icon of proxy host", strayIcon: true},
		{name: "insert-icon", kind: "INSERT", table: "proxy_host_icons", want: "re-insert icon of proxy host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Foreign keys stay off so the stray icon row can name the host id after the host is gone, which is the state under test.
			db := setupProxyHostTestDB(t, testutil.WithoutForeignKeys())
			service := NewProxyHostService(db)
			uuid := "reinsert-" + tc.name
			host, _ := seedRestoreHost(t, service, uuid, uuid+".example.com")
			setHostEmojiIcon(t, db, host.ID)
			snap, err := service.DeleteSnapshot(host.ID)
			require.NoError(t, err)
			require.NotNil(t, snap.Icon)
			if tc.strayIcon {
				require.NoError(t, db.Create(&models.ProxyHostIcon{
					UUID: uuid + "-stray", ProxyHostID: host.ID, Source: models.IconSourceEmoji, Emoji: "🎁",
				}).Error)
			}
			refuseOn(t, db, tc.kind, tc.table)

			err = service.ReinsertDeleted(snap)

			assert.ErrorContains(t, err, tc.want)
			assert.NotErrorIs(t, err, ErrRestoreSuperseded)
			_, getErr := service.GetByID(host.ID)
			assert.Error(t, getErr, "a failed re-insert rolls back and the host stays deleted")
		})
	}
}
