package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestProxyHostUpdateWritesTheLocationSet covers a changed, a removed and an added location in one update: the kept
// uuid keeps its row, the removed row is gone and the added row gets a new uuid.
func TestProxyHostUpdateWritesTheLocationSet(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, stored := seedLocationRows(t, service, "loc-write",
		models.Location{UUID: "loc-a", Path: "/a", ForwardHost: "127.0.0.1", ForwardPort: 9001},
		models.Location{UUID: "loc-b", Path: "/b", ForwardHost: "127.0.0.1", ForwardPort: 9002},
	)
	current, err := service.Snapshot(hostID)
	require.NoError(t, err)
	edited := current.Host
	edited.Locations = []models.Location{
		{UUID: stored["/a"].UUID, Path: "/a2", ForwardHost: "127.0.0.1", ForwardPort: 9001},
		{UUID: "loc-c", Path: "/c", ForwardHost: "127.0.0.1", ForwardPort: 9003},
	}

	require.NoError(t, service.UpdateAs(&edited, true))

	after, err := service.Snapshot(hostID)
	require.NoError(t, err)
	require.Len(t, after.Locations, 2)
	kept, added := after.Locations[0], after.Locations[1]
	assert.Equal(t, stored["/a"].ID, kept.ID, "the changed location keeps its row")
	assert.Equal(t, stored["/a"].UUID, kept.UUID)
	assert.Equal(t, "/a2", kept.Path)
	assert.Equal(t, hostID, kept.ProxyHostID)
	assert.Equal(t, "/c", added.Path)
	assert.NotEmpty(t, added.UUID)
	assert.NotEqual(t, "loc-c", added.UUID, "an added location gets a uuid from the service")
	assert.NotContains(t, locationPaths(after.Locations), "/b", "a location not sent is removed")
}

func TestProxyHostUpdateEmptySetRemovesEveryLocation(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "loc-empty", "loc-empty.example.com")
	empty := []models.Location{}

	_, written, err := service.updateByID(host.ID, ProxyHostPatch{Locations: &empty}, defaultPatchRun(true))

	require.NoError(t, err)
	assert.Empty(t, written.Locations)
	snap, snapErr := service.Snapshot(host.ID)
	require.NoError(t, snapErr)
	assert.Empty(t, snap.Locations)
}

// TestProxyHostUpdateLocationUUIDsStayWithinTheHost: a uuid of another host's location, and a uuid sent twice, never
// touch the other host's row.
func TestProxyHostUpdateLocationUUIDsStayWithinTheHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, stored := seedRestoreHost(t, service, "loc-foreign", "loc-foreign.example.com")
	_, otherRows := seedLocationRows(t, service, "loc-other", models.Location{UUID: "other-loc", Path: "/o", ForwardHost: "10.0.0.9", ForwardPort: 9009})
	otherBefore := storedLocationRow(t, db, otherRows["/o"].ID)
	aUUID := stored.Locations[0].UUID

	sent := []models.Location{
		{UUID: "other-loc", Path: "/x", ForwardHost: "10.0.0.1", ForwardPort: 9100},
		{UUID: aUUID, Path: "/a", ForwardHost: "10.0.0.1", ForwardPort: 9001},
		{UUID: aUUID, Path: "/a-twice", ForwardHost: "10.0.0.1", ForwardPort: 9001},
	}
	_, written, err := service.updateByID(host.ID, ProxyHostPatch{Locations: &sent}, defaultPatchRun(true))
	require.NoError(t, err)

	require.Len(t, written.Locations, 3)
	assert.Equal(t, stored.Locations[0].ID, written.Locations[0].ID, "the first use of a stored uuid keeps the row")
	assert.NotEqual(t, "other-loc", written.Locations[1].UUID)
	assert.NotEqual(t, written.Locations[1].UUID, written.Locations[2].UUID)
	assert.Equal(t, otherBefore, storedLocationRow(t, db, otherBefore.ID), "the other host's row is untouched")
}

func TestProxyHostUpdateIgnoresAClientProxyHostID(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "loc-owner", "loc-owner.example.com")
	sent := []models.Location{{UUID: "owner-new", ProxyHostID: 999, Path: "/n", ForwardHost: "10.0.0.1", ForwardPort: 9100}}

	_, written, err := service.updateByID(host.ID, ProxyHostPatch{Locations: &sent}, defaultPatchRun(true))

	require.NoError(t, err)
	require.Len(t, written.Locations, 1)
	assert.Equal(t, host.ID, written.Locations[0].ProxyHostID)
}

func TestProxyHostCreateGivesEveryLocationAFreshUUID(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host := models.ProxyHost{
		UUID: "loc-create", DomainNames: "loc-create.example.com", ForwardHost: "10.0.0.1", ForwardPort: 8080,
		Locations: []models.Location{{UUID: "client-chosen", Path: "/c", ForwardHost: "10.0.0.1", ForwardPort: 9100}},
	}

	written, err := service.CreateAsSnapshot(&host, true)

	require.NoError(t, err)
	require.Len(t, written.Locations, 1)
	assert.NotEqual(t, "client-chosen", written.Locations[0].UUID)
	assert.NotEmpty(t, written.Locations[0].UUID)
}

// TestProxyHostUpdateRefusedApplyRestoresTheLocationSet: the restore puts back the old rows with their old ids.
func TestProxyHostUpdateRefusedApplyRestoresTheLocationSet(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "loc-refused", "loc-refused.example.com")
	before, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	sent := []models.Location{{UUID: before.Locations[0].UUID, Path: "/a2", ForwardHost: "10.0.0.1", ForwardPort: 9001}}

	_, written, err := service.updateByID(host.ID, ProxyHostPatch{Locations: &sent}, defaultPatchRun(true))
	require.NoError(t, err)
	require.NoError(t, service.RestoreUpdated(before, written))

	after, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	// The restore re-stamps updated_at, so the rows are compared without timestamps.
	assert.Equal(t, storedStateOf(before).Locations, storedStateOf(after).Locations, "the old rows come back with their old ids and uuids")
}

// TestProxyHostUpdateRestoreSkippedAfterALaterLocationEdit: a location edited after the refused write is kept.
func TestProxyHostUpdateRestoreSkippedAfterALaterLocationEdit(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "loc-later", "loc-later.example.com")
	before, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	sent := []models.Location{{UUID: before.Locations[0].UUID, Path: "/a2", ForwardHost: "10.0.0.1", ForwardPort: 9001}}
	_, written, err := service.updateByID(host.ID, ProxyHostPatch{Locations: &sent}, defaultPatchRun(true))
	require.NoError(t, err)
	// Another request edits a location of the written set.
	later := written.Host
	later.Locations = append([]models.Location{}, written.Locations...)
	later.Locations[0].ForwardPort = 9555
	require.NoError(t, service.UpdateAs(&later, true))

	err = service.RestoreUpdated(before, written)

	require.ErrorIs(t, err, ErrRestoreSuperseded)
}

// TestProxyHostUpdateKeptLocationSetIsNotRewrittenByChecks: the checks normalise the locations of the result, never
// the stored snapshot the caller holds.
func TestProxyHostUpdateKeptLocationSetIsNotRewrittenByChecks(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, stored := seedRestoreHost(t, service, "loc-kept", "loc-kept.example.com")
	require.NoError(t, db.Model(&models.Location{}).Where("id = ?", stored.Locations[0].ID).Update("forward_scheme", "HTTPS").Error)

	before, _, err := service.updateByID(host.ID, ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.Name = "kept"
		return nil
	}}, defaultPatchRun(true))

	require.NoError(t, err)
	assert.Equal(t, "HTTPS", before.Locations[0].ForwardScheme, "the snapshot holds the stored value")
}

func TestProxyHostUpdateLocationsOnAPathPrefixedHostAreRefused(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "loc-prefix", "loc-prefix.example.com")
	sent := []models.Location{{UUID: "p-new", Path: "/p", ForwardHost: "10.0.0.1", ForwardPort: 9100}}
	patch := ProxyHostPatch{
		Apply:     func(h *models.ProxyHost) error { h.PathPrefix = "/web"; return nil },
		Locations: &sent,
	}

	_, _, err := service.updateByID(host.ID, patch, defaultPatchRun(true))

	assert.ErrorIs(t, err, errPathPrefixWithLocations)
}

// TestProxyHostUpdateStorageFailuresWriteNothing: a failed write of any location statement fails the update with
// ErrHostStorage and leaves the host and its locations as they were.
func TestProxyHostUpdateStorageFailuresWriteNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kind, table string
		locations         func(stored []models.Location) []models.Location
	}{
		{name: "host-row", kind: "UPDATE", table: "proxy_hosts", locations: func(s []models.Location) []models.Location { return s }},
		{name: "delete", kind: "DELETE", table: "locations", locations: func([]models.Location) []models.Location { return []models.Location{} }},
		{name: "update", kind: "UPDATE", table: "locations", locations: func(s []models.Location) []models.Location {
			s[0].Path = "/changed"
			return s
		}},
		{name: "insert", kind: "INSERT", table: "locations", locations: func(s []models.Location) []models.Location {
			return append(s, models.Location{UUID: "added", Path: "/new", ForwardHost: "10.0.0.1", ForwardPort: 9100})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := setupProxyHostTestDB(t)
			service := NewProxyHostService(db)
			host, _ := seedRestoreHost(t, service, "loc-fail-"+tc.name, "loc-fail-"+tc.name+".example.com")
			before, err := service.Snapshot(host.ID)
			require.NoError(t, err)
			refuseOn(t, db, tc.kind, tc.table)
			sent := tc.locations(append([]models.Location{}, before.Locations...))

			_, _, err = service.updateByID(host.ID, ProxyHostPatch{Locations: &sent}, defaultPatchRun(true))

			require.ErrorIs(t, err, ErrHostStorage)
			after, snapErr := service.Snapshot(host.ID)
			require.NoError(t, snapErr)
			assert.Equal(t, before.Locations, after.Locations)
		})
	}
}
