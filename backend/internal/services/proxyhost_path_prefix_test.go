package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"gorm.io/gorm"
)

// pathHost builds a proxy host on domains with the given path prefix. It is the shape the handler hands the service.
func pathHost(uuid, domains, prefix string) *models.ProxyHost {
	return &models.ProxyHost{UUID: uuid, DomainNames: domains, ForwardHost: "127.0.0.1", ForwardPort: 80, PathPrefix: prefix}
}

// disableHost writes enabled=false after create, because GORM's default:true would otherwise restore it.
func disableHost(t *testing.T, db *gorm.DB, host *models.ProxyHost) {
	t.Helper()
	require.NoError(t, db.Model(host).Update("enabled", false).Error)
}

func countHosts(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&count).Error)
	return count
}

func TestProxyHostService_CreateStoresNormalizedPrefix(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := pathHost("pp-create", "app.example.com", "  /Deploy/  ")
	require.NoError(t, svc.Create(host))
	assert.Equal(t, "/Deploy", host.PathPrefix, "the stored value is trimmed and loses its trailing slash, but keeps case")

	stored, err := svc.GetByUUID("pp-create")
	require.NoError(t, err)
	assert.Equal(t, "/Deploy", stored.PathPrefix)
}

func TestProxyHostService_CreateRefusesInvalidPrefix(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := pathHost("pp-bad", "app.example.com", "site.example.com/deploy")
	assert.ErrorIs(t, svc.Create(host), ErrPathPrefixForm)
	assert.Zero(t, countHosts(t, db))
}

func TestProxyHostService_UpdateRefusesInvalidPrefix(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("pp-u", "app.example.com", "")))

	stored, err := svc.GetByUUID("pp-u")
	require.NoError(t, err)
	stored.PathPrefix = "/emergency/security-reset"
	assert.ErrorIs(t, svc.Update(stored), ErrPathPrefixRecovery)
}

func TestProxyHostService_SamePrefixOnSharedDomainIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("first", "app.example.com", "/deploy")))

	assert.ErrorIs(t, svc.Create(pathHost("second", "app.example.com", "/DEPLOY")), errRouteExists, "prefix keys compare case-insensitively")
	assert.ErrorIs(t, svc.Create(pathHost("third", "other.example.com,app.example.com", "/deploy")), errRouteExists, "one shared domain is enough")
	assert.Equal(t, int64(1), countHosts(t, db))
}

func TestProxyHostService_DifferentPrefixesAndHostOnlyCoexist(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("main", "app.example.com", "")))
	require.NoError(t, svc.Create(pathHost("deploy", "app.example.com", "/deploy")))
	require.NoError(t, svc.Create(pathHost("oauth", "app.example.com", "/oauth")))

	assert.Equal(t, int64(3), countHosts(t, db))
}

func TestProxyHostService_HostOnlyAfterPrefixedOnSameDomainIsAllowed(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("deploy", "app.example.com", "/deploy")))

	require.NoError(t, svc.Create(pathHost("main", "app.example.com", "")), "the main host is created beside its prefixed host")
}

func TestProxyHostService_DisabledDuplicateRouteIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	existing := pathHost("disabled", "app.example.com", "/deploy")
	require.NoError(t, svc.Create(existing))
	disableHost(t, db, existing)

	assert.ErrorIs(t, svc.Create(pathHost("new", "app.example.com", "/deploy")), errRouteExists)
}

func TestProxyHostService_PrefixedHostWithLocationsIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := pathHost("pp-loc", "app.example.com", "/deploy")
	host.Locations = []models.Location{{UUID: "loc-1", Path: "/api", ForwardHost: "127.0.0.1", ForwardPort: 81}}
	assert.ErrorIs(t, svc.Create(host), errPathPrefixWithLocations)
	assert.Zero(t, countHosts(t, db))
}

func TestProxyHostService_UpdateRefusesPrefixWhileStoredLocationsExist(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	host := pathHost("stored-loc", "app.example.com", "")
	host.Locations = []models.Location{{UUID: "loc-2", Path: "/api", ForwardHost: "127.0.0.1", ForwardPort: 81}}
	require.NoError(t, svc.Create(host))

	// The handler loads the stored host, so its locations are present even when the request omits them.
	stored, err := svc.GetByUUID("stored-loc")
	require.NoError(t, err)
	require.Len(t, stored.Locations, 1)
	stored.PathPrefix = "/deploy"
	assert.ErrorIs(t, svc.Update(stored), errPathPrefixWithLocations)
}

func TestProxyHostService_UpdateClearsPrefix(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("clear", "app.example.com", "/deploy")))

	stored, err := svc.GetByUUID("clear")
	require.NoError(t, err)
	stored.PathPrefix = ""
	require.NoError(t, svc.Update(stored))

	after, err := svc.GetByUUID("clear")
	require.NoError(t, err)
	assert.Empty(t, after.PathPrefix)
}

func TestProxyHostService_UpdateChangesPrefixAndKeepsRouteUnique(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("taken", "app.example.com", "/oauth")))
	require.NoError(t, svc.Create(pathHost("mover", "app.example.com", "/deploy")))

	stored, err := svc.GetByUUID("mover")
	require.NoError(t, err)
	stored.PathPrefix = "/oauth"
	assert.ErrorIs(t, svc.Update(stored), errRouteExists)

	stored.PathPrefix = "/release"
	require.NoError(t, svc.Update(stored), "an update keeps its own row out of the conflict check")
	after, err := svc.GetByUUID("mover")
	require.NoError(t, err)
	assert.Equal(t, "/release", after.PathPrefix)
}

func TestProxyHostService_PrefixOnRedirectionDomainIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	require.NoError(t, db.AutoMigrate(&models.RedirectionHost{}))
	svc := NewProxyHostService(db)
	require.NoError(t, db.Create(&models.RedirectionHost{UUID: "rh", DomainNames: "app.example.com", TargetURL: "https://new.example.com", StatusCode: 301}).Error)

	assert.ErrorContains(t, svc.Create(pathHost("pp-r", "app.example.com", "/deploy")), "domain already in use by another host")
	assert.NoError(t, svc.Create(pathHost("pp-other", "other.example.com", "/deploy")))
}

func TestProxyHostService_PrefixMatchesOtherHostsLocationIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	owner := pathHost("owner", "app.example.com", "")
	owner.Locations = []models.Location{{UUID: "loc-3", Path: "/Deploy", ForwardHost: "127.0.0.1", ForwardPort: 81}}
	require.NoError(t, svc.Create(owner))

	assert.ErrorIs(t, svc.Create(pathHost("pp-l", "app.example.com", "/deploy")), errLocationPathTaken)
}

func TestProxyHostService_LocationMatchesOtherHostsPrefixIsRefused(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)
	require.NoError(t, svc.Create(pathHost("prefixed", "app.example.com", "/oauth")))

	host := pathHost("loc-owner", "app.example.com", "")
	host.Locations = []models.Location{{UUID: "loc-4", Path: "/oauth", ForwardHost: "127.0.0.1", ForwardPort: 81}}
	assert.ErrorIs(t, svc.Create(host), errLocationPathTaken)
}

func TestProxyHostService_RecoveryPathRefusedOnWrite(t *testing.T) {
	db := setupProxyHostTestDB(t)
	svc := NewProxyHostService(db)

	assert.ErrorIs(t, svc.Create(pathHost("rec", "app.example.com", "/emergency/security-reset")), ErrPathPrefixRecovery)
	assert.Zero(t, countHosts(t, db))
}
