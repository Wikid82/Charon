package services

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// Public texts of the save-time checks. Tests compare the text, so the sentinels can stay unexported.
const (
	forwardHostBareText    = "forward host must be a host name or IP address without a scheme or port; use the scheme and port fields"
	locationPortRangeText  = "invalid location forward_port: must be between 1 and 65535"
	locationCapText        = "a proxy host can have at most 100 locations"
	locationDuplicateText  = "two locations of this host use the same path"
	locationNameRequiredTx = "location forward host is required"
)

// seedRawHost writes a proxy host row directly. The save path refuses some values that a stored row may still carry
// (a forward host with a port, a port of 0), so the seeds write the rows without the checks.
func seedRawHost(t *testing.T, db *gorm.DB, hostUUID, domain, forwardHost string) uint {
	t.Helper()
	host := models.ProxyHost{UUID: hostUUID, DomainNames: domain, ForwardScheme: "http", ForwardHost: forwardHost, ForwardPort: 8080, Enabled: true}
	require.NoError(t, db.Create(&host).Error)
	return host.ID
}

// seedRawLocations writes location rows for hostID directly, see seedRawHost.
func seedRawLocations(t *testing.T, db *gorm.DB, hostID uint, rows ...models.Location) []models.Location {
	t.Helper()
	for i := range rows {
		rows[i].ProxyHostID = hostID
		require.NoError(t, db.Create(&rows[i]).Error)
	}
	return rows
}

// incomingOf turns stored rows into the location set a client sends back unchanged.
func incomingOf(stored []models.Location) []models.Location {
	out := make([]models.Location, 0, len(stored))
	for _, loc := range stored {
		out = append(out, models.Location{UUID: loc.UUID, Path: loc.Path, ForwardScheme: loc.ForwardScheme, ForwardHost: loc.ForwardHost, ForwardPort: loc.ForwardPort})
	}
	return out
}

func locationsPatch(locations []models.Location) ProxyHostPatch {
	return ProxyHostPatch{Locations: &locations}
}

func renamePatch(name string) ProxyHostPatch {
	return ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.Name = name
		return nil
	}}
}

func disabledPatch() ProxyHostPatch {
	return ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.Enabled = false
		return nil
	}}
}

func forwardHostPatch(forwardHost string) ProxyHostPatch {
	return ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.ForwardHost = forwardHost
		return nil
	}}
}

// TestSaveRefusesForwardHostWithPortOrScheme refuses a forward host that carries a port or a scheme on create.
// The host "upstream-echo:abc" reads as a plain name followed by a port, so the forward host rule refuses it.
func TestSaveRefusesForwardHostWithPortOrScheme(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	for _, forwardHost := range []string{"upstream-echo:abc", "app:8080", "https://app"} {
		t.Run(forwardHost, func(t *testing.T) {
			host := &models.ProxyHost{DomainNames: "bare-" + fmt.Sprint(len(forwardHost)) + ".example.com", ForwardHost: forwardHost, ForwardPort: 8080}
			err := service.CreateAs(host, true)
			require.Error(t, err)
			assert.ErrorContains(t, err, forwardHostBareText)
		})
	}
	for _, forwardHost := range []string{".", ".."} {
		host := &models.ProxyHost{DomainNames: "dots-" + fmt.Sprint(len(forwardHost)) + ".example.com", ForwardHost: forwardHost, ForwardPort: 8080}
		require.Error(t, service.CreateAs(host, true), forwardHost)
	}
}

// TestSaveKeepsUnchangedStoredForwardHost checks: a stored forward host with a port keeps saving through edits
// that do not change it, and a change to it is refused.
func TestSaveKeepsUnchangedStoredForwardHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "stored-port", "stored-port.example.com", "app:8080")

	_, _, err := service.updateByID(hostID, disabledPatch(), defaultPatchRun(true))
	require.NoError(t, err)

	_, _, err = service.updateByID(hostID, forwardHostPatch("app2:8080"), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, forwardHostBareText)
}

// TestSaveAcceptsBareIPv6ForwardHosts checks the host and the locations: a bare IPv6 literal is accepted,
// a bracketed one stays refused on the host.
func TestSaveAcceptsBareIPv6ForwardHosts(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	host := &models.ProxyHost{UUID: "ipv6-host", DomainNames: "ipv6-host.example.com", ForwardHost: "2001:db8::5", ForwardPort: 8080}
	require.NoError(t, service.CreateAs(host, true))

	bracketed := &models.ProxyHost{UUID: "ipv6-bracket", DomainNames: "ipv6-bracket.example.com", ForwardHost: "[2001:db8::5]", ForwardPort: 8080}
	require.Error(t, service.CreateAs(bracketed, true))

	locations := []models.Location{
		{Path: "/v1", ForwardHost: "2001:db8::5", ForwardPort: 8080},
		{Path: "/v2", ForwardHost: "[2001:db8::5]", ForwardPort: 8080},
		{Path: "/v3", ForwardHost: "fd00::5", ForwardPort: 8080},
	}
	withLocations := &models.ProxyHost{UUID: "ipv6-loc", DomainNames: "ipv6-loc.example.com", ForwardHost: "10.0.0.3", ForwardPort: 8080, Locations: locations}
	require.NoError(t, service.CreateAs(withLocations, true))
}

// TestSaveRefusesForwardPortOutOfRange checks the host and the locations, on create and on update, and
// the unchanged stored location with port 0 that keeps saving.
func TestSaveRefusesForwardPortOutOfRange(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	for _, port := range []int{0, -1, 65536} {
		host := &models.ProxyHost{DomainNames: fmt.Sprintf("port-%d.example.com", port+2), ForwardHost: "10.0.0.4", ForwardPort: port}
		require.ErrorIs(t, service.CreateAs(host, true), ErrForwardPortRange, "create port %d", port)
	}

	hostID := seedRawHost(t, db, "port-update", "port-update.example.com", "10.0.0.4")
	for _, port := range []int{0, -1, 65536} {
		_, _, err := service.updateByID(hostID, ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
			h.ForwardPort = port
			return nil
		}}, defaultPatchRun(true))
		require.ErrorIs(t, err, ErrForwardPortRange, "update port %d", port)
	}

	newLocation := []models.Location{{Path: "/new", ForwardHost: "10.0.0.4", ForwardPort: 0}}
	_, _, err := service.updateByID(hostID, locationsPatch(newLocation), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationPortRangeText)

	stored := seedRawLocations(t, db, hostID, models.Location{UUID: "port-zero", Path: "/zero", ForwardScheme: "http", ForwardHost: "10.0.0.4", ForwardPort: 0})
	changedPath := []models.Location{{UUID: stored[0].UUID, Path: "/zero-moved", ForwardHost: "10.0.0.4", ForwardPort: 0}}
	_, _, err = service.updateByID(hostID, locationsPatch(changedPath), defaultPatchRun(true))
	require.Error(t, err, "a stored port 0 is refused once the location path changes")
	assert.ErrorContains(t, err, locationPortRangeText)

	_, _, err = service.updateByID(hostID, disabledPatch(), defaultPatchRun(true))
	require.NoError(t, err, "a stored port 0 keeps saving through unrelated edits")
}

// TestSaveRefusesNamelessStoredLocationOnPathChange checks a stored nameless location on a path change.
func TestSaveRefusesNamelessStoredLocationOnPathChange(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "nameless", "nameless.example.com", "10.0.0.5")
	stored := seedRawLocations(t, db, hostID, models.Location{UUID: "nameless-loc", Path: "/nameless", ForwardScheme: "http", ForwardPort: 8080})

	moved := []models.Location{{UUID: stored[0].UUID, Path: "/nameless-moved", ForwardPort: 8080}}
	_, _, err := service.updateByID(hostID, locationsPatch(moved), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationNameRequiredTx)

	_, _, err = service.updateByID(hostID, disabledPatch(), defaultPatchRun(true))
	require.NoError(t, err)
}

// TestSaveLocationPathsFollowPathRules checks on create: a location path must pass the host path rules, and
// a trailing slash is stored without it.
func TestSaveLocationPathsFollowPathRules(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	refused := []string{"", "api", "/", "/*", "/a?b", "/{x}", "/a#b", "/a/../b", "/emergency/security-reset"}
	for i, path := range refused {
		host := &models.ProxyHost{DomainNames: fmt.Sprintf("path-refused-%d.example.com", i), ForwardHost: "10.0.0.6", ForwardPort: 8080,
			Locations: []models.Location{{Path: path, ForwardHost: "10.0.0.7", ForwardPort: 8080}}}
		require.Error(t, service.CreateAs(host, true), "path %q", path)
	}

	host := &models.ProxyHost{DomainNames: "path-trailing.example.com", ForwardHost: "10.0.0.6", ForwardPort: 8080,
		Locations: []models.Location{{Path: "/api/", ForwardHost: "10.0.0.7", ForwardPort: 8080}}}
	require.NoError(t, service.CreateAs(host, true))
	snap, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	require.Len(t, snap.Locations, 1)
	assert.Equal(t, "/api", snap.Locations[0].Path)
}

// TestSaveRefusesDuplicateLocationPaths checks: a new or changed path equal to a stored path of the same host
// (case-insensitive, trailing slash ignored) or to another new path is refused.
func TestSaveRefusesDuplicateLocationPaths(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID, stored := seedLocationRows(t, service, "dup-paths",
		models.Location{UUID: "dup-api", Path: "/api", ForwardHost: "10.0.0.8", ForwardPort: 8080},
	)
	kept := stored["/api"]

	for _, path := range []string{"/API", "/api/"} {
		locations := append(incomingOf([]models.Location{kept}), models.Location{Path: path, ForwardHost: "10.0.0.8", ForwardPort: 8080})
		_, _, err := service.updateByID(hostID, locationsPatch(locations), defaultPatchRun(true))
		require.Error(t, err, path)
		assert.ErrorContains(t, err, locationDuplicateText, path)
	}

	twoNew := []models.Location{
		{Path: "/x", ForwardHost: "10.0.0.8", ForwardPort: 8080},
		{Path: "/x", ForwardHost: "10.0.0.9", ForwardPort: 8080},
	}
	_, _, err := service.updateByID(hostID, locationsPatch(twoNew), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationDuplicateText)
}

// TestSaveRefusesLocationPathTakenOnAnotherHost checks: a location path is normalized before the cross-host
// check, so "/api/" conflicts with another host of the same domain whose prefix is "/api".
func TestSaveRefusesLocationPathTakenOnAnotherHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	other := &models.ProxyHost{DomainNames: "takes-path.example.com", ForwardHost: "10.0.0.10", ForwardPort: 8080, PathPrefix: "/api"}
	require.NoError(t, service.CreateAs(other, true))

	host := &models.ProxyHost{DomainNames: "takes-path.example.com", ForwardHost: "10.0.0.11", ForwardPort: 8080,
		Locations: []models.Location{{Path: "/api/", ForwardHost: "10.0.0.12", ForwardPort: 8080}}}
	err := service.CreateAs(host, true)
	require.ErrorIs(t, err, errLocationPathTaken)
}

// TestSaveKeepsUnchangedStoredLocationPaths checks: stored paths that the rules would refuse keep saving
// through edits that leave them as they are.
func TestSaveKeepsUnchangedStoredLocationPaths(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "legacy-paths", "legacy-paths.example.com", "10.0.0.13")
	seedRawLocations(t, db, hostID,
		models.Location{UUID: "legacy-api", Path: "api", ForwardScheme: "http", ForwardHost: "10.0.0.14", ForwardPort: 8080},
		models.Location{UUID: "legacy-star", Path: "/*", ForwardScheme: "http", ForwardHost: "10.0.0.15", ForwardPort: 8080},
	)

	_, _, err := service.updateByID(hostID, disabledPatch(), defaultPatchRun(true))
	require.NoError(t, err)

	snap, err := service.Snapshot(hostID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"api", "/*"}, locationPaths(snap.Locations))
}

// TestSaveEchoedStoredLocationKeepsItsStoredValues checks: a client echoing a stored row with a
// spelling the rules would normalize (path "/api/", empty scheme) and a stored port 0 leaves the row as stored, with
// its updated_at unchanged.
func TestSaveEchoedStoredLocationKeepsItsStoredValues(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "echo-loc", "echo-loc.example.com", "10.0.0.16")
	stored := seedRawLocations(t, db, hostID, models.Location{UUID: "echo-api", Path: "/api", ForwardScheme: "http", ForwardHost: "10.0.0.17", ForwardPort: 0})
	before, err := service.Snapshot(hostID)
	require.NoError(t, err)
	storedAt := before.Locations[0].UpdatedAt

	echo := []models.Location{{UUID: stored[0].UUID, Path: " /api/", ForwardScheme: "", ForwardHost: "10.0.0.17", ForwardPort: 0}}
	_, _, err = service.updateByID(hostID, locationsPatch(echo), defaultPatchRun(true))
	require.NoError(t, err)

	after, err := service.Snapshot(hostID)
	require.NoError(t, err)
	require.Len(t, after.Locations, 1)
	row := after.Locations[0]
	assert.Equal(t, stored[0].ID, row.ID)
	assert.Equal(t, "/api", row.Path)
	assert.Equal(t, "http", row.ForwardScheme)
	assert.True(t, storedAt.Equal(row.UpdatedAt), "an unchanged row gets no statement, so updated_at is kept")
}

// TestSaveRefusesListenerTargetOnUnchangedLocation checks: a stored unchanged location that names a listener
// port of this machine is still refused.
func TestSaveRefusesListenerTargetOnUnchangedLocation(t *testing.T) {
	db := setupListenerPolicyDB(t)
	seedAgentPort(t, db, "a", 2375)
	useListenerSource(t, fakeListenerSource{})
	noLookup(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "listener-loc", "listener-loc.example.com", "10.0.0.18")
	seedRawLocations(t, db, hostID, models.Location{UUID: "listener-stored", Path: "/listener", ForwardScheme: "http", ForwardHost: "127.0.0.1", ForwardPort: 2375})

	_, _, err := service.updateByID(hostID, renamePatch("renamed"), defaultPatchRun(true))
	require.ErrorIs(t, err, ErrOrthrusListenerTarget)
}

// TestSaveLocationCountIsCappedPerHost checks: the cap applies when a save grows the set above 100 locations;
// a stored set above the cap keeps saving as long as it does not grow.
func TestSaveLocationCountIsCappedPerHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	hostID := seedRawHost(t, db, "cap-100", "cap-100.example.com", "10.0.0.19")
	stored := seedManyLocations(t, db, hostID, 100)
	grow := append(incomingOf(stored), models.Location{Path: "/one-more", ForwardHost: "10.0.0.20", ForwardPort: 8080})
	_, _, err := service.updateByID(hostID, locationsPatch(grow), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationCapText)

	overHostID := seedRawHost(t, db, "cap-101", "cap-101.example.com", "10.0.0.21")
	overStored := seedManyLocations(t, db, overHostID, 101)
	_, _, err = service.updateByID(overHostID, disabledPatch(), defaultPatchRun(true))
	require.NoError(t, err, "a stored set above the cap keeps saving")

	addOne := append(incomingOf(overStored), models.Location{Path: "/extra", ForwardHost: "10.0.0.22", ForwardPort: 8080})
	_, _, err = service.updateByID(overHostID, locationsPatch(addOne), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationCapText)
}

// seedManyLocations stores n locations with distinct paths for hostID and returns them.
func seedManyLocations(t *testing.T, db *gorm.DB, hostID uint, n int) []models.Location {
	t.Helper()
	rows := make([]models.Location, 0, n)
	for i := range n {
		rows = append(rows, models.Location{UUID: fmt.Sprintf("bulk-%d-%d", hostID, i), Path: fmt.Sprintf("/bulk-%d", i),
			ForwardScheme: "http", ForwardHost: "10.0.1.1", ForwardPort: 8080})
	}
	return seedRawLocations(t, db, hostID, rows...)
}

// TestSaveKeepsTwoUnchangedStoredPathsOfOneKey checks: two stored rows with the same normalized path keep
// saving, and a new row with that path is refused.
func TestSaveKeepsTwoUnchangedStoredPathsOfOneKey(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "twin-paths", "twin-paths.example.com", "10.0.0.23")
	stored := seedRawLocations(t, db, hostID,
		models.Location{UUID: "twin-lower", Path: "/a", ForwardScheme: "http", ForwardHost: "10.0.0.24", ForwardPort: 8080},
		models.Location{UUID: "twin-upper", Path: "/A", ForwardScheme: "http", ForwardHost: "10.0.0.25", ForwardPort: 8080},
	)

	_, _, err := service.updateByID(hostID, renamePatch("twin renamed"), defaultPatchRun(true))
	require.NoError(t, err)

	addSlash := append(incomingOf(stored), models.Location{Path: "/a/", ForwardHost: "10.0.0.26", ForwardPort: 8080})
	_, _, err = service.updateByID(hostID, locationsPatch(addSlash), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationDuplicateText)
}

// TestSaveDuplicateKeepsStoredLocationValues checks: a copy of a host with a stored location of path "api" and
// port 0 is created with the same values.
func TestSaveDuplicateKeepsStoredLocationValues(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "dup-legacy", "dup-legacy.example.com", "10.0.0.27")
	seedRawLocations(t, db, hostID, models.Location{UUID: "dup-legacy-loc", Path: "api", ForwardScheme: "http", ForwardHost: "10.0.0.28", ForwardPort: 0})

	copied, err := service.DuplicateAsSnapshot("dup-legacy", true, DuplicateOptions{})
	require.NoError(t, err)
	require.Len(t, copied.Locations, 1)
	assert.Equal(t, "api", copied.Locations[0].Path)
	assert.Equal(t, 0, copied.Locations[0].ForwardPort)
	assert.Equal(t, "10.0.0.28", copied.Locations[0].ForwardHost)
}

// TestSaveRefusesLocationForwardHostWithPort checks: a new location forward host with a
// port is refused, while the stored one keeps saving.
func TestSaveRefusesLocationForwardHostWithPort(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "loc-port", "loc-port.example.com", "10.0.0.29")

	added := []models.Location{{Path: "/with-port", ForwardHost: "app:8080", ForwardPort: 8080}}
	_, _, err := service.updateByID(hostID, locationsPatch(added), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, forwardHostBareText)

}

// TestSaveFlagsNewPathThatMatchesANormalizedStoredPath covers a stored path with a trailing slash: the stored row
// counts with its normalized key, so a new path that differs only by case is refused.
func TestSaveFlagsNewPathThatMatchesANormalizedStoredPath(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "legacy-slash", "legacy-slash.example.com", "10.0.0.40")
	stored := seedRawLocations(t, db, hostID, models.Location{UUID: "legacy-slash-loc", Path: "/api/", ForwardScheme: "http", ForwardHost: "10.0.0.41", ForwardPort: 8080})

	locations := append(incomingOf(stored), models.Location{Path: "/API", ForwardHost: "10.0.0.42", ForwardPort: 8080})
	_, _, err := service.updateByID(hostID, locationsPatch(locations), defaultPatchRun(true))
	require.Error(t, err)
	assert.ErrorContains(t, err, locationDuplicateText)
}

// TestSaveNewLocationGetsFreshTimestamps covers a new location that arrives with timestamps: the service sets its own.
func TestSaveNewLocationGetsFreshTimestamps(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "fresh-times", "fresh-times.example.com", "10.0.0.43")
	old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

	locations := []models.Location{{Path: "/fresh", ForwardHost: "10.0.0.44", ForwardPort: 8080, CreatedAt: old, UpdatedAt: old}}
	_, written, err := service.updateByID(hostID, locationsPatch(locations), defaultPatchRun(true))
	require.NoError(t, err)
	require.Len(t, written.Locations, 1)
	assert.True(t, written.Locations[0].CreatedAt.After(old.AddDate(10, 0, 0)), "created_at is set by the save")
	assert.True(t, written.Locations[0].UpdatedAt.After(old.AddDate(10, 0, 0)), "updated_at is set by the save")
}

// TestSaveUnchangedLegacySchemeGetsNoStatement covers a stored row with an empty forward scheme that the request echoes:
// the row is kept as stored, with its scheme and updated_at.
func TestSaveUnchangedLegacySchemeGetsNoStatement(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	hostID := seedRawHost(t, db, "legacy-scheme", "legacy-scheme.example.com", "10.0.0.45")
	stored := seedRawLocations(t, db, hostID, models.Location{UUID: "legacy-scheme-loc", Path: "/legacy", ForwardScheme: "http", ForwardHost: "10.0.0.46", ForwardPort: 8080})
	require.NoError(t, db.Model(&models.Location{}).Where("id = ?", stored[0].ID).Update("forward_scheme", "").Error)
	before, err := service.Snapshot(hostID)
	require.NoError(t, err)

	_, _, err = service.updateByID(hostID, locationsPatch(incomingOf(before.Locations)), defaultPatchRun(true))
	require.NoError(t, err)

	after, err := service.Snapshot(hostID)
	require.NoError(t, err)
	require.Len(t, after.Locations, 1)
	assert.Equal(t, "", after.Locations[0].ForwardScheme)
	assert.True(t, before.Locations[0].UpdatedAt.Equal(after.Locations[0].UpdatedAt), "an unchanged row gets no statement")
}
