package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// setupRouteUniquenessTestDB migrates every table the route checks read: proxy hosts with their locations, and
// redirection hosts for the cross-table checks.
func setupRouteUniquenessTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.RedirectionHost{}))
	return db
}

func seedRouteHost(t *testing.T, db *gorm.DB, uuid, domains, prefix string, enabled bool, locations ...models.Location) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID:        uuid,
		DomainNames: domains,
		PathPrefix:  prefix,
		ForwardHost: "127.0.0.1",
		ForwardPort: 80,
		Enabled:     enabled,
		Locations:   locations,
	}
	require.NoError(t, db.Create(&host).Error)
	// GORM's default:true would turn a false value back into true on create, so a disabled row is written after.
	if !enabled {
		require.NoError(t, db.Model(&host).Update("enabled", false).Error)
	}
	return host
}

func TestRoutesOverlap_SamePrefixOnSharedDomain(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	overlap, err := routesOverlap(db, "app.example.com", "/deploy", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.True(t, overlap)
}

func TestRoutesOverlap_PrefixKeyIsCaseInsensitive(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/Deploy", true)

	overlap, err := routesOverlap(db, "app.example.com", "/deploy", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.True(t, overlap)
}

func TestRoutesOverlap_DifferentPrefixesDoNotOverlap(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)
	seedRouteHost(t, db, "b", "app.example.com", "", true)

	overlap, err := routesOverlap(db, "app.example.com", "/oauth", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.False(t, overlap)

	overlap, err = routesOverlap(db, "app.example.com", "", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.True(t, overlap, "a host-only route shares its key with another host-only route")
}

func TestRoutesOverlap_DisabledRowsCount(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", false)

	overlap, err := routesOverlap(db, "app.example.com", "/deploy", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.True(t, overlap)
}

func TestRoutesOverlap_ExcludesOwnRow(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	self := seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	overlap, err := routesOverlap(db, "app.example.com", "/deploy", &models.ProxyHost{}, self.ID)
	require.NoError(t, err)
	assert.False(t, overlap)
}

func TestRoutesOverlap_EmptyDomainsNeverOverlap(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	overlap, err := routesOverlap(db, " , ", "/deploy", &models.ProxyHost{}, 0)
	require.NoError(t, err)
	assert.False(t, overlap)
}

func TestRoutesOverlap_RedirectionRowsHaveNoPrefix(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	require.NoError(t, db.Create(&models.RedirectionHost{UUID: "rh", DomainNames: "old.example.com", TargetURL: "https://new.example.com", StatusCode: 301}).Error)

	overlap, err := routesOverlap(db, "old.example.com", "", &models.RedirectionHost{}, 0)
	require.NoError(t, err)
	assert.True(t, overlap)

	overlap, err = routesOverlap(db, "old.example.com", "/deploy", &models.RedirectionHost{}, 0)
	require.NoError(t, err)
	assert.False(t, overlap, "a redirection row claims its domain with no prefix, so a prefixed route does not match it")
}

func TestRoutesOverlap_MissingTableIsAnError(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	_, err = routesOverlap(db, "app.example.com", "/deploy", &models.ProxyHost{}, 0)
	assert.Error(t, err)
}

func TestCheckSameTableRouteConflict_HostOnlyReportsDomainExists(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "", true)

	err := checkSameTableRouteConflict(db, "app.example.com", "", 0)
	assert.ErrorIs(t, err, errDomainExists)
}

func TestCheckSameTableRouteConflict_PrefixedReportsRouteExists(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	err := checkSameTableRouteConflict(db, "app.example.com", "/deploy", 0)
	assert.ErrorIs(t, err, errRouteExists)
}

func TestCheckSameTableRouteConflict_DifferentPrefixAllowed(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "", true)

	assert.NoError(t, checkSameTableRouteConflict(db, "app.example.com", "/deploy", 0))
}

func TestCheckSameTableRouteConflict_HostOnlyAgainstPrefixedAllowed(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	assert.NoError(t, checkSameTableRouteConflict(db, "app.example.com", "", 0))
}

func TestCheckLocationPathConflict_PrefixMatchesOtherHostsLocation(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "other", "app.example.com", "", true, models.Location{UUID: "l1", Path: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 80})

	err := checkLocationPathConflict(db, "app.example.com", "/deploy", nil, 0)
	assert.ErrorIs(t, err, errLocationPathTaken)
}

func TestCheckLocationPathConflict_PrefixCaseInsensitive(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "other", "app.example.com", "", true, models.Location{UUID: "l1", Path: "/Deploy", ForwardHost: "10.0.0.2", ForwardPort: 80})

	err := checkLocationPathConflict(db, "app.example.com", "/deploy", nil, 0)
	assert.ErrorIs(t, err, errLocationPathTaken)
}

func TestCheckLocationPathConflict_LocationMatchesOtherHostsPrefix(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "prefixed", "app.example.com", "/oauth", true)

	locations := []models.Location{{UUID: "new", Path: "/oauth", ForwardHost: "10.0.0.3", ForwardPort: 80}}
	err := checkLocationPathConflict(db, "app.example.com", "", locations, 0)
	assert.ErrorIs(t, err, errLocationPathTaken)
}

func TestCheckLocationPathConflict_DisabledOtherHostCounts(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "other", "app.example.com", "", false, models.Location{UUID: "l1", Path: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 80})

	err := checkLocationPathConflict(db, "app.example.com", "/deploy", nil, 0)
	assert.ErrorIs(t, err, errLocationPathTaken)
}

func TestCheckLocationPathConflict_NoSharedDomainAllowed(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "other", "other.example.com", "", true, models.Location{UUID: "l1", Path: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 80})

	assert.NoError(t, checkLocationPathConflict(db, "app.example.com", "/deploy", nil, 0))
}

func TestCheckLocationPathConflict_DifferentPathAllowed(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "other", "app.example.com", "", true, models.Location{UUID: "l1", Path: "/oauth", ForwardHost: "10.0.0.2", ForwardPort: 80})

	assert.NoError(t, checkLocationPathConflict(db, "app.example.com", "/deploy", []models.Location{{Path: "/api"}}, 0))
}

func TestCheckLocationPathConflict_ExcludesOwnRow(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	self := seedRouteHost(t, db, "self", "app.example.com", "", true, models.Location{UUID: "l1", Path: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 80})

	assert.NoError(t, checkLocationPathConflict(db, "app.example.com", "/deploy", nil, self.ID))
}

func TestCheckLocationPathConflict_NothingToCheckSkipsQuery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	// No prefix and no locations: nothing can conflict, so the (unmigrated) table is never read.
	assert.NoError(t, checkLocationPathConflict(db, "app.example.com", "", nil, 0))
}

func TestCheckLocationPathConflict_LoadErrorIsReturned(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)

	assert.Error(t, checkLocationPathConflict(db, "app.example.com", "/deploy", nil, 0))
}

func TestLoadHostRoutes_RedirectionTableHasNoPrefix(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	require.NoError(t, db.Create(&models.RedirectionHost{UUID: "rh", DomainNames: "old.example.com", TargetURL: "https://new.example.com", StatusCode: 301}).Error)

	rows, err := loadHostRoutes(db, &models.RedirectionHost{}, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "old.example.com", rows[0].DomainNames)
	assert.Empty(t, rows[0].PathPrefix)
}

func TestLoadHostRoutes_ReadsPrefixAndSkipsExcludedRow(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)
	self := seedRouteHost(t, db, "b", "app.example.com", "", true)

	rows, err := loadHostRoutes(db, &models.ProxyHost{}, self.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "/deploy", rows[0].PathPrefix)
}

func TestCheckCrossTableDomainConflict_ReturnsSentinel(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	require.NoError(t, db.Create(&models.RedirectionHost{UUID: "rh", DomainNames: "claimed.example.com", TargetURL: "https://new.example.com", StatusCode: 301}).Error)

	err := checkCrossTableDomainConflict(db, "claimed.example.com", &models.RedirectionHost{})

	require.Error(t, err)
	assert.ErrorIs(t, err, errCrossTableDomainTaken)
	assert.EqualError(t, err, "domain already in use by another host")
}

func TestRouteClaimFree_FreeWhenNothingCollides(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "other.example.com", "/deploy", true)

	free, err := routeClaimFree(db, "copy.app.example.com", "/deploy", []models.Location{{Path: "/api"}})

	require.NoError(t, err)
	assert.True(t, free)
}

func TestRouteClaimFree_HostOnlyRouteTakenIsNotFree(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "", true)

	free, err := routeClaimFree(db, "app.example.com", "", nil)

	require.NoError(t, err)
	assert.False(t, free)
}

func TestRouteClaimFree_PrefixedRouteTakenIsNotFree(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "/deploy", true)

	free, err := routeClaimFree(db, "app.example.com", "/deploy", nil)

	require.NoError(t, err)
	assert.False(t, free)
}

func TestRouteClaimFree_LocationPathTakenIsNotFree(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	seedRouteHost(t, db, "a", "app.example.com", "", true, models.Location{Path: "/deploy"})

	free, err := routeClaimFree(db, "app.example.com", "/deploy", nil)

	require.NoError(t, err)
	assert.False(t, free)
}

func TestRouteClaimFree_RedirectionDomainTakenIsNotFree(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	require.NoError(t, db.Create(&models.RedirectionHost{UUID: "rh", DomainNames: "app.example.com", TargetURL: "https://new.example.com", StatusCode: 301}).Error)

	free, err := routeClaimFree(db, "app.example.com", "/deploy", nil)

	require.NoError(t, err)
	assert.False(t, free)
}

func TestRouteClaimFree_StorageErrorIsReturned(t *testing.T) {
	db := setupRouteUniquenessTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	free, err := routeClaimFree(db, "app.example.com", "/deploy", nil)

	require.Error(t, err)
	assert.False(t, free)
}
