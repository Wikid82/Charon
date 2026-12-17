package services

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func TestProxyHostDeleteSnapshotCarriesAndRemovesIcon(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	icons := NewHostIconService(db)
	host, _ := seedRestoreHost(t, service, "delete-icon", "delete-icon.example.com")
	stored, err := icons.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: testPNGBytes()})
	require.NoError(t, err)

	snap, err := service.DeleteSnapshot(host.ID)
	require.NoError(t, err)

	require.NotNil(t, snap.Icon, "the delete snapshot keeps the icon row for a possible rollback")
	assert.Equal(t, stored.ID, snap.Icon.ID)
	assert.Equal(t, stored.UUID, snap.Icon.UUID)
	assert.Equal(t, stored.SHA256, snap.Icon.SHA256)
	assert.Equal(t, testPNGBytes(), snap.Icon.Data)

	_, err = icons.Meta(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound, "the delete removes the icon in the same transaction")
}

func TestProxyHostRefusedDeleteKeepsIconByteIdentical(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	icons := NewHostIconService(db)
	host, _ := seedRestoreHost(t, service, "refused-delete", "refused-delete.example.com")
	before, err := icons.Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceUpload, Data: testPNGBytes()})
	require.NoError(t, err)

	// The handler calls DeleteSnapshot, then ReinsertDeleted when the Caddy apply fails.
	snap, err := service.DeleteSnapshot(host.ID)
	require.NoError(t, err)
	require.NoError(t, service.ReinsertDeleted(snap))

	after, err := icons.Get(host.ID)
	require.NoError(t, err)
	assert.Equal(t, before.ID, after.ID, "the icon keeps its original id")
	assert.Equal(t, before.UUID, after.UUID, "the icon keeps its original UUID")
	assert.Equal(t, before.ProxyHostID, after.ProxyHostID)
	assert.Equal(t, before.Source, after.Source)
	assert.Equal(t, before.SHA256, after.SHA256)
	assert.Equal(t, before.Data, after.Data, "the image bytes are byte-identical")
}

func TestProxyHostDeleteWithoutIconRestoresNoIcon(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "no-icon", "no-icon.example.com")

	snap, err := service.DeleteSnapshot(host.ID)
	require.NoError(t, err)
	assert.Nil(t, snap.Icon)

	require.NoError(t, service.ReinsertDeleted(snap))
	_, err = NewHostIconService(db).Meta(host.ID)
	assert.ErrorIs(t, err, ErrIconNotFound)
}

func TestProxyHostReinsertDeletedRemovesStrayIconRow(t *testing.T) {
	t.Parallel()
	// Foreign keys stay off so the stray icon row can name the host id after the host is gone, which is the state under test.
	db := setupProxyHostTestDB(t, testutil.WithoutForeignKeys())
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "stray-icon", "stray-icon.example.com")
	snap, err := service.DeleteSnapshot(host.ID)
	require.NoError(t, err)

	// A row left behind for the deleted host id must not survive a re-insert of the host.
	require.NoError(t, db.Create(&models.ProxyHostIcon{
		UUID:        "stray-icon-row",
		ProxyHostID: host.ID,
		Source:      models.IconSourceEmoji,
		Emoji:       "🎁",
	}).Error)

	require.NoError(t, service.ReinsertDeleted(snap))

	var strays int64
	require.NoError(t, db.Model(&models.ProxyHostIcon{}).Where("proxy_host_id = ?", host.ID).Count(&strays).Error)
	assert.Zero(t, strays)
}

func TestProxyHostRemoveCreatedRemovesIconSetAfterTheCreate(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, written := seedRestoreHost(t, service, "created-icon", "created-icon.example.com")
	_, err := NewHostIconService(db).Set(host.ID, models.ProxyHostIcon{Source: models.IconSourceEmoji, Emoji: "🎁"})
	require.NoError(t, err)

	require.NoError(t, service.RemoveCreated(written))

	var icons int64
	require.NoError(t, db.Model(&models.ProxyHostIcon{}).Where("proxy_host_id = ?", host.ID).Count(&icons).Error)
	assert.Zero(t, icons, "a refused create removes an icon attached in between")
}

func TestStoredStateIgnoresIcon(t *testing.T) {
	t.Parallel()
	host := models.ProxyHost{ID: 7, UUID: "state-icon", DomainNames: "state.example.com"}
	withIcon := ProxyHostSnapshot{Host: host, Icon: &models.ProxyHostIcon{ID: 3, UUID: "icon", Source: models.IconSourceEmoji, Emoji: "🎁"}}
	withoutIcon := ProxyHostSnapshot{Host: host}

	assert.Nil(t, storedStateOf(withIcon).Icon, "stored state never carries an icon")
	assert.True(t, sameStoredState(withIcon, withoutIcon), "icon presence does not make a host look changed")
	assert.True(t, sameStoredState(withoutIcon, withIcon))
}
