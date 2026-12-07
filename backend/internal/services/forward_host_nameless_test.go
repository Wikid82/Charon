package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
)

// namelessForwardHostSpellings are forward host values that name no host or
// address once normalized.
var namelessForwardHostSpellings = []string{
	"", " ", "[]", "[", "]", ".", "..", ":8080", "http://", "https://", "http://[]",
}

// emptyNameForwardHostSpellings are the spellings whose normalized form is empty,
// the set the generator guard and the target policy refuse on every port.
var emptyNameForwardHostSpellings = []string{
	"", " ", "[]", "[", "]", ".", ":8080", "http://", "https://", "http://[]",
}

const (
	msgForwardHostRequired     = "forward host is required"
	msgLocationForwardRequired = "location forward host is required"
	msgForwardHostInvalid      = "forward host must be a valid IP address or hostname"
)

// noNameResolves makes every name lookup fail. A spelling that is not an address is
// refused by the save-time rules, so no lookup has to succeed here.
func noNameResolves(t *testing.T) {
	t.Helper()
	stubLookup(t, func(context.Context, string) ([]net.IPAddr, error) {
		return nil, errors.New("no such host")
	})
}

// requireRefusedWith asserts that err is one of the messages a refusal may carry.
func requireRefusedWith(t *testing.T, err error, messages ...string) {
	t.Helper()
	require.Error(t, err)
	assert.Contains(t, messages, err.Error())
}

func TestForwardHostSpellingsWithoutAHostAreRefusedOnCreate(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	for _, admin := range []bool{false, true} {
		for _, sp := range namelessForwardHostSpellings {
			host := &models.ProxyHost{DomainNames: "nameless.example.com", ForwardHost: sp, ForwardPort: 8080}
			requireRefusedWith(t, svc.CreateAs(host, admin), msgForwardHostRequired, msgForwardHostInvalid)
		}
	}
}

func TestForwardHostSpellingsWithoutAHostAreRefusedOnUpdate(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	ok := &models.ProxyHost{DomainNames: "named.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080}
	require.NoError(t, svc.CreateAs(ok, true))

	for _, sp := range namelessForwardHostSpellings {
		update := &models.ProxyHost{ID: ok.ID, DomainNames: ok.DomainNames, ForwardHost: sp, ForwardPort: 8080}
		requireRefusedWith(t, svc.UpdateAs(update, true), msgForwardHostRequired, msgForwardHostInvalid)
	}
}

func TestForwardLocationSpellingsWithoutAHostAreRefusedOnCreate(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	for _, sp := range namelessForwardHostSpellings {
		host := &models.ProxyHost{
			DomainNames: "loc-nameless.example.com",
			ForwardHost: "127.0.0.1",
			ForwardPort: 8080,
			Locations:   []models.Location{{Path: "/api", ForwardHost: sp, ForwardPort: 9001}},
		}
		requireRefusedWith(t, svc.CreateAs(host, true), msgLocationForwardRequired, msgForwardHostInvalid)
	}
}

func TestForwardLocationSpellingsWithoutAHostAreRefusedOnUpdate(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	host := &models.ProxyHost{DomainNames: "loc-upd.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080}
	require.NoError(t, svc.CreateAs(host, true))

	for _, sp := range namelessForwardHostSpellings {
		update := &models.ProxyHost{
			ID:          host.ID,
			DomainNames: host.DomainNames,
			ForwardHost: "127.0.0.1",
			ForwardPort: 8080,
			Locations:   []models.Location{{UUID: "new-loc", Path: "/api", ForwardHost: sp, ForwardPort: 9001}},
		}
		requireRefusedWith(t, svc.UpdateAs(update, true), msgLocationForwardRequired, msgForwardHostInvalid)
	}
}

// createHostWithNamelessStoredLocation creates a host with one location, then
// empties that location's forward host in the database, the state an older row
// can be in.
func createHostWithNamelessStoredLocation(t *testing.T, db *gorm.DB, svc *ProxyHostService, domain, locUUID string) *models.ProxyHost {
	t.Helper()
	host := &models.ProxyHost{
		UUID:        "host-" + locUUID,
		DomainNames: domain,
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
		Locations:   []models.Location{{UUID: locUUID, Path: "/a", ForwardHost: "127.0.0.1", ForwardPort: 9001}},
	}
	require.NoError(t, svc.CreateAs(host, true))
	require.NoError(t, db.Model(&models.Location{}).Where("uuid = ?", locUUID).Update("forward_host", "").Error)
	return host
}

// A stored location whose forward host is empty does not block an update that
// leaves that location as it is stored.
func TestStoredLocationWithoutAHostDoesNotBlockUnrelatedUpdate(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	host := createHostWithNamelessStoredLocation(t, db, svc, "stored-loc.example.com", "stored-loc")

	stored, err := svc.GetByUUID(host.UUID)
	require.NoError(t, err)
	require.Len(t, stored.Locations, 1)
	stored.Enabled = false
	require.NoError(t, svc.UpdateAs(stored, true))
}

// A stored nameless location keeps saving when its port or scheme changes and its
// forward host stays empty.
func TestStoredNamelessLocationAcceptsPortAndSchemeEdit(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	host := createHostWithNamelessStoredLocation(t, db, svc, "loc-edit.example.com", "edit-loc")

	stored, err := svc.GetByUUID(host.UUID)
	require.NoError(t, err)
	require.Len(t, stored.Locations, 1)
	stored.Locations[0].ForwardPort = 9002
	stored.Locations[0].ForwardScheme = "https"
	require.NoError(t, svc.UpdateAs(stored, true))
}

// Setting a nameless stored location to a value that still names no host is refused.
func TestStoredNamelessLocationRefusesStillNamelessEdit(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	host := createHostWithNamelessStoredLocation(t, db, svc, "loc-still.example.com", "still-loc")

	for _, sp := range []string{".", ":9"} {
		stored, err := svc.GetByUUID(host.UUID)
		require.NoError(t, err)
		require.Len(t, stored.Locations, 1)
		stored.Locations[0].ForwardHost = sp
		requireRefusedWith(t, svc.UpdateAs(stored, true), msgLocationForwardRequired)
	}
}

// A location uuid that belongs to another host is not exempt from the naming rule,
// even when that location is stored without a forward host.
func TestNamelessLocationOfAnotherHostIsNotExempt(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)

	createHostWithNamelessStoredLocation(t, db, svc, "other-owner.example.com", "other-loc")
	own := &models.ProxyHost{
		UUID:        "own-host",
		DomainNames: "own-loc.example.com",
		ForwardHost: "127.0.0.1",
		ForwardPort: 8080,
		Locations:   []models.Location{{UUID: "own-loc", Path: "/own", ForwardHost: "127.0.0.1", ForwardPort: 9001}},
	}
	require.NoError(t, svc.CreateAs(own, true))

	stored, err := svc.GetByUUID(own.UUID)
	require.NoError(t, err)
	stored.Locations = []models.Location{{UUID: "other-loc", Path: "/x", ForwardHost: "", ForwardPort: 9001}}
	requireRefusedWith(t, svc.UpdateAs(stored, true), msgLocationForwardRequired)
}

// loadStoredLocationForwardHosts returns an empty set for a host without an id and
// wraps a failed query.
func TestLoadStoredLocationForwardHostsHandlesIDAndQueryError(t *testing.T) {
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	stored, err := loadStoredLocationForwardHosts(db, 0)
	require.NoError(t, err)
	assert.Empty(t, stored)

	_, err = loadStoredLocationForwardHosts(db, 1)
	require.ErrorContains(t, err, "load stored locations:")
}

// checkHostWrite returns the error when the stored locations of the host cannot be read.
func TestCheckHostWriteReturnsStoredLocationLoadError(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	svc := NewProxyHostService(db)
	require.NoError(t, db.Migrator().DropTable(&models.Location{}))

	host := &models.ProxyHost{DomainNames: "load-error.example.com", ForwardHost: "127.0.0.1", ForwardPort: 8080}
	err := svc.checkHostWrite(db, host, 1, true, forwardVerdicts{})
	require.ErrorContains(t, err, "load stored locations:")
}

func TestForwardTargetGuardRefusesEmptyForwardNameOnEveryPort(t *testing.T) {
	db := setupListenerPolicyDB(t)
	useListenerSource(t, fakeListenerSource{})
	noNameResolves(t)
	guard := NewListenerTargetGuard(db)

	for _, sp := range emptyNameForwardHostSpellings {
		for _, port := range []int{0, 8080, 2375} {
			refused, err := guard.RefusesForwardTarget(sp, port)
			require.NoError(t, err)
			assert.True(t, refused, "spelling %q port %d", sp, port)
		}
	}

	refused, err := guard.RefusesForwardTarget("127.0.0.1", 8080)
	require.NoError(t, err)
	assert.False(t, refused)
}

func TestForwardTargetPolicySpellingsWithoutAHostAreRefused(t *testing.T) {
	db := setupListenerPolicyDB(t)
	noNameResolves(t)

	for _, sp := range emptyNameForwardHostSpellings {
		for _, port := range []int{0, 8080} {
			require.ErrorIs(t, refuseForwardTarget(db, sp, port, forwardVerdicts{}), ErrForwardTargetAddress,
				"spelling %q port %d", sp, port)
		}
	}
}
