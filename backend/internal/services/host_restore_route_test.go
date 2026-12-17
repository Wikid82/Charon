package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
)

// restoreRouteSetup stores a prefixed host and returns its snapshot after a delete, so each test can claim the route
// before reinserting it.
func restoreRouteSetup(t *testing.T, service *ProxyHostService, uuid, domains, prefix string, locations ...models.Location) ProxyHostSnapshot {
	t.Helper()
	host := &models.ProxyHost{UUID: uuid, DomainNames: domains, ForwardHost: "10.0.0.1", ForwardPort: 8080, PathPrefix: prefix, Locations: locations}
	require.NoError(t, service.Create(host))
	before, err := service.Snapshot(host.ID)
	require.NoError(t, err)
	require.NoError(t, service.Delete(host.ID))
	return before
}

func TestProxyHostReinsertDeletedRestoresPrefixedHostBesideMainHost(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	before := restoreRouteSetup(t, service, "restore-prefix", "restore-prefix.example.com", "/deploy")
	main := models.ProxyHost{UUID: "restore-main", DomainNames: "restore-prefix.example.com", ForwardHost: "10.0.0.2", ForwardPort: 1}
	require.NoError(t, db.Create(&main).Error)

	require.NoError(t, service.ReinsertDeleted(before), "a host-only host on the domain does not supersede a prefixed one")

	restored, err := service.GetByUUID("restore-prefix")
	require.NoError(t, err)
	assert.Equal(t, "/deploy", restored.PathPrefix)
}

func TestProxyHostReinsertDeletedSupersededByTheSameRoute(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	before := restoreRouteSetup(t, service, "restore-same", "restore-same.example.com", "/deploy")
	claim := models.ProxyHost{UUID: "restore-claim", DomainNames: "restore-same.example.com", PathPrefix: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 1}
	require.NoError(t, db.Create(&claim).Error)

	err := service.ReinsertDeleted(before)

	require.ErrorIs(t, err, ErrRestoreSuperseded)
	require.ErrorIs(t, err, errRouteExists)
}

func TestProxyHostReinsertDeletedSupersededByALocationOnThePrefix(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	before := restoreRouteSetup(t, service, "restore-loc", "restore-loc.example.com", "/deploy")
	claim := models.ProxyHost{UUID: "restore-loc-claim", DomainNames: "restore-loc.example.com", ForwardHost: "10.0.0.2", ForwardPort: 1,
		Locations: []models.Location{{UUID: "restore-loc-path", Path: "/deploy", ForwardHost: "10.0.0.2", ForwardPort: 2}}}
	require.NoError(t, db.Create(&claim).Error)

	err := service.ReinsertDeleted(before)

	require.ErrorIs(t, err, ErrRestoreSuperseded)
	require.ErrorIs(t, err, errLocationPathTaken)
}

func TestProxyHostReinsertDeletedHostOnlySupersededByAPrefixOnALocationPath(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	before := restoreRouteSetup(t, service, "restore-hostonly", "restore-hostonly.example.com", "",
		models.Location{UUID: "restore-hostonly-loc", Path: "/oauth", ForwardHost: "10.0.0.1", ForwardPort: 9})
	claim := models.ProxyHost{UUID: "restore-prefix-claim", DomainNames: "restore-hostonly.example.com", PathPrefix: "/oauth", ForwardHost: "10.0.0.2", ForwardPort: 1}
	require.NoError(t, db.Create(&claim).Error)

	err := service.ReinsertDeleted(before)

	require.ErrorIs(t, err, ErrRestoreSuperseded)
	require.ErrorIs(t, err, errLocationPathTaken)
}
