package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// seedLocationRows stores a host with the given location rows and returns the host id and the stored rows by path.
func seedLocationRows(t *testing.T, service *ProxyHostService, uuid string, locations ...models.Location) (hostID uint, byPath map[string]models.Location) {
	t.Helper()
	host := models.ProxyHost{UUID: uuid, DomainNames: uuid + ".example.com", ForwardHost: "10.0.0.1", ForwardPort: 8080, Locations: locations}
	require.NoError(t, service.CreateAs(&host, true))
	stored, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	byPath = make(map[string]models.Location, len(stored.Locations))
	for _, loc := range stored.Locations {
		byPath[loc.Path] = loc
	}
	return host.ID, byPath
}

func TestMergeLocationSetMatchesStoredUUIDsAndAddsTheRest(t *testing.T) {
	t.Parallel()
	stored := []models.Location{
		{ID: 1, UUID: "loc-a", ProxyHostID: 7, Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{ID: 2, UUID: "loc-b", ProxyHostID: 7, Path: "/b", ForwardHost: "10.0.0.1", ForwardPort: 9002},
	}
	incoming := []models.Location{
		{UUID: "loc-a", Path: "/a2", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{UUID: "loc-c", Path: "/c", ForwardHost: "10.0.0.1", ForwardPort: 9003},
	}

	merged := mergeLocationSet(7, stored, incoming)

	require.Len(t, merged, 2)
	assert.Equal(t, uint(1), merged[0].ID, "a uuid of the host's own stored set keeps that row")
	assert.Equal(t, "loc-a", merged[0].UUID)
	assert.Equal(t, "/a2", merged[0].Path)
	assert.Equal(t, uint(7), merged[0].ProxyHostID)
	assert.Zero(t, merged[1].ID, "an unmatched location is a new row")
	assert.NotEmpty(t, merged[1].UUID)
	assert.NotEqual(t, "loc-c", merged[1].UUID, "the sent uuid of a new row is replaced")
	assert.Equal(t, "/c", merged[1].Path)
	assert.Equal(t, uint(7), merged[1].ProxyHostID)
	assert.Equal(t, "/b", stored[1].Path, "the stored set is not modified")
}

func TestMergeLocationSetTreatsForeignRepeatedAndEmptyUUIDsAsNew(t *testing.T) {
	t.Parallel()
	stored := []models.Location{{ID: 1, UUID: "loc-a", ProxyHostID: 7, Path: "/a"}}
	incoming := []models.Location{
		{UUID: "other-host-loc", Path: "/x", ForwardHost: "10.0.0.2", ForwardPort: 80},
		{UUID: "loc-a", Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{UUID: "loc-a", Path: "/a-again", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{Path: "/empty", ForwardHost: "10.0.0.3", ForwardPort: 81},
	}

	merged := mergeLocationSet(7, stored, incoming)

	require.Len(t, merged, 4)
	assert.Zero(t, merged[0].ID)
	assert.NotEqual(t, "other-host-loc", merged[0].UUID)
	assert.Equal(t, uint(1), merged[1].ID, "the first use of a stored uuid keeps the row")
	assert.Zero(t, merged[2].ID, "a repeated uuid is a new row")
	assert.NotEqual(t, merged[0].UUID, merged[2].UUID, "every new row gets its own uuid")
	assert.NotEqual(t, "loc-a", merged[2].UUID)
	assert.Zero(t, merged[3].ID)
	assert.NotEmpty(t, merged[3].UUID)
	for _, row := range merged {
		assert.Equal(t, uint(7), row.ProxyHostID)
	}
}

func TestMergeLocationSetWithNothingSentRemovesEverything(t *testing.T) {
	t.Parallel()
	stored := []models.Location{{ID: 1, UUID: "loc-a", ProxyHostID: 7, Path: "/a"}}

	assert.Empty(t, mergeLocationSet(7, stored, nil))
}

func TestWriteLocationSetDeletesUpdatesAndInserts(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, stored := seedLocationRows(t, service, "write-set",
		models.Location{UUID: "w-a", Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		models.Location{UUID: "w-b", Path: "/b", ForwardHost: "10.0.0.1", ForwardPort: 9002},
		models.Location{UUID: "w-c", Path: "/c", ForwardHost: "10.0.0.1", ForwardPort: 9003},
	)
	unchangedBefore := storedLocationRow(t, db, stored["/c"].ID).UpdatedAt

	incoming := []models.Location{
		{ID: stored["/a"].ID, UUID: stored["/a"].UUID, ProxyHostID: hostID, Path: "/a2", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{ID: stored["/c"].ID, UUID: stored["/c"].UUID, ProxyHostID: hostID, Path: "/c", ForwardScheme: "http", ForwardHost: "10.0.0.1", ForwardPort: 9003},
		{UUID: "w-new", ProxyHostID: hostID, Path: "/d", ForwardHost: "10.0.0.4", ForwardPort: 9004, ForwardScheme: "https"},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return writeLocationSet(tx, hostID, incoming) }))

	after, err := service.Snapshot(hostID)
	require.NoError(t, err)
	got := map[string]models.Location{}
	for _, loc := range after.Locations {
		got[loc.Path] = loc
	}
	require.Len(t, after.Locations, 3)
	assert.Equal(t, stored["/a"].ID, got["/a2"].ID, "a changed row keeps its id")
	assert.Equal(t, stored["/a"].UUID, got["/a2"].UUID)
	assert.NotContains(t, got, "/b", "a row not in the set is removed")
	assert.Equal(t, "https", got["/d"].ForwardScheme, "sent values are kept on insert")
	assert.Equal(t, "w-new", got["/d"].UUID)
	assert.Equal(t, unchangedBefore, storedLocationRow(t, db, stored["/c"].ID).UpdatedAt, "an equal row gets no update")
}

func TestWriteLocationSetWithAnEmptySetRemovesAllRows(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, _ := seedLocationRows(t, service, "write-empty",
		models.Location{UUID: "e-a", Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
	)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return writeLocationSet(tx, hostID, nil) }))

	snap, err := service.Snapshot(hostID)
	require.NoError(t, err)
	assert.Empty(t, snap.Locations)
}

func TestWriteLocationSetRefusesARowOfAnotherHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, _ := seedLocationRows(t, service, "write-foreign",
		models.Location{UUID: "f-a", Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
	)
	otherID, other := seedLocationRows(t, service, "write-other",
		models.Location{UUID: "o-a", Path: "/o", ForwardHost: "10.0.0.1", ForwardPort: 9001},
	)

	err := db.Transaction(func(tx *gorm.DB) error {
		return writeLocationSet(tx, hostID, []models.Location{{ID: other["/o"].ID, UUID: "o-a", Path: "/o", ForwardHost: "10.0.0.1", ForwardPort: 9001}})
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrHostStorage)
	snap, snapErr := service.Snapshot(otherID)
	require.NoError(t, snapErr)
	assert.Equal(t, []string{"/o"}, locationPaths(snap.Locations), "the other host is untouched")
}

func TestInsertLocationRowsKeepsSentValues(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, _ := seedLocationRows(t, service, "insert-rows")

	rows := []models.Location{
		{UUID: "ins-a", ProxyHostID: 999, Path: "/a", ForwardScheme: "https", ForwardHost: "10.0.0.1", ForwardPort: 0},
		{UUID: "ins-b", Path: "/b", ForwardHost: "10.0.0.2", ForwardPort: 9002},
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return insertLocationRows(tx, hostID, rows) }))

	snap, err := service.Snapshot(hostID)
	require.NoError(t, err)
	require.Len(t, snap.Locations, 2)
	assert.Equal(t, hostID, snap.Locations[0].ProxyHostID, "the owner is the host being written")
	assert.Equal(t, "https", snap.Locations[0].ForwardScheme)
	assert.Equal(t, 0, snap.Locations[0].ForwardPort, "a sent zero port is kept")
	assert.Equal(t, "ins-b", snap.Locations[1].UUID)
	assert.Empty(t, rows[0].ID, "the caller's rows are not given ids")
}

func TestInsertLocationRowsWithNoRowsWritesNothing(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, _ := seedLocationRows(t, service, "insert-none")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return insertLocationRows(tx, hostID, nil) }))

	snap, err := service.Snapshot(hostID)
	require.NoError(t, err)
	assert.Empty(t, snap.Locations)
}

func TestInsertLocationRowsReportsAStorageError(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, _ := seedLocationRows(t, service, "insert-refused")
	refuseOn(t, db, "INSERT", "locations")

	err := db.Transaction(func(tx *gorm.DB) error {
		return insertLocationRows(tx, hostID, []models.Location{{UUID: "ins-x", Path: "/x", ForwardHost: "10.0.0.1", ForwardPort: 80}})
	})

	assert.ErrorIs(t, err, ErrHostStorage)
}

// storedLocationRow reads one location row by id.
func storedLocationRow(t *testing.T, db *gorm.DB, id uint) models.Location {
	t.Helper()
	var loc models.Location
	require.NoError(t, db.First(&loc, id).Error)
	return loc
}

// TestDuplicateLocationInsertFailureIsStorageError: a copy whose location cannot be inserted is not created at all.
func TestDuplicateLocationInsertFailureIsStorageError(t *testing.T) {
	t.Parallel()
	db := dupTestDB(t)
	src := seedDupSource(t, db, func(h *models.ProxyHost) {
		h.Locations = []models.Location{{UUID: "dup-src-loc", Path: "/api", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 9001}}
	})
	refuseOn(t, db, "INSERT", "locations")

	_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})

	assert.ErrorIs(t, err, ErrHostStorage)
	var copies int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&copies).Error)
	assert.EqualValues(t, 1, copies, "only the source is stored")
}
