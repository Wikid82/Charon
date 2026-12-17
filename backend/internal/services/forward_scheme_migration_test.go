package services

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
	"github.com/styxworks/charon/backend/internal/testutil/gormfault"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func setupForwardSchemeMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Location{}, &models.Setting{}))
	return db
}

// seedSchemeHost writes a host with the given scheme straight to the database, without the service, so the stored spelling is exact.
func seedSchemeHost(t *testing.T, db *gorm.DB, domain, scheme string, locations ...models.Location) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID: "uuid-" + domain, DomainNames: domain, ForwardHost: "app.lan", ForwardPort: 8080,
		ForwardScheme: scheme, Enabled: true, Locations: locations,
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

func storedHostScheme(t *testing.T, db *gorm.DB, domain string) string {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", domain).First(&host).Error)
	return host.ForwardScheme
}

func TestMigrateForwardSchemes_ResetsHTTPSRowsOnce(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)
	seedSchemeHost(t, db, "a.example.com", "https")
	seedSchemeHost(t, db, "b.example.com", "HTTPS")
	seedSchemeHost(t, db, "c.example.com", " https ")
	seedSchemeHost(t, db, "d.example.com", "http")
	seedSchemeHost(t, db, "e.example.com", "ftp")
	seedSchemeHost(t, db, "f.example.com", "https", models.Location{
		UUID: "loc-f", Path: "/api", ForwardHost: "api.lan", ForwardPort: 9443, ForwardScheme: "https",
	})

	hosts, locations, err := MigrateForwardSchemes(db)

	require.NoError(t, err)
	assert.Equal(t, int64(4), hosts)
	assert.Equal(t, int64(1), locations)
	assert.Equal(t, "http", storedHostScheme(t, db, "a.example.com"))
	assert.Equal(t, "http", storedHostScheme(t, db, "b.example.com"))
	assert.Equal(t, "http", storedHostScheme(t, db, "c.example.com"))
	assert.Equal(t, "http", storedHostScheme(t, db, "d.example.com"))
	assert.Equal(t, "ftp", storedHostScheme(t, db, "e.example.com"), "values other than https are not rewritten")
	assert.Equal(t, "http", storedHostScheme(t, db, "f.example.com"))
	var loc models.Location
	require.NoError(t, db.Where("uuid = ?", "loc-f").First(&loc).Error)
	assert.Equal(t, "http", loc.ForwardScheme)
	assert.True(t, forwardSchemeMarkerExists(t, db))
}

func TestMigrateForwardSchemes_LeavesUpdatedAtAlone(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)
	stamp := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	host := seedSchemeHost(t, db, "stamp.example.com", "https")
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).UpdateColumn("updated_at", stamp).Error)

	_, _, err := MigrateForwardSchemes(db)
	require.NoError(t, err)

	var after models.ProxyHost
	require.NoError(t, db.Where("id = ?", host.ID).First(&after).Error)
	assert.True(t, after.UpdatedAt.Equal(stamp), "a data repair is not a user edit: updated_at %v", after.UpdatedAt)
}

func TestMigrateForwardSchemes_RunsOnlyOnce(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)
	seedSchemeHost(t, db, "first.example.com", "https")
	_, _, err := MigrateForwardSchemes(db)
	require.NoError(t, err)

	// A later choice of HTTPS is honoured: the marker stops the reset from running again.
	seedSchemeHost(t, db, "later.example.com", "https")
	hosts, locations, err := MigrateForwardSchemes(db)

	require.NoError(t, err)
	assert.Zero(t, hosts)
	assert.Zero(t, locations)
	assert.Equal(t, "https", storedHostScheme(t, db, "later.example.com"))
}

func TestMigrateForwardSchemes_FreshDatabaseWritesMarkerWithoutChanges(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)

	hosts, locations, err := MigrateForwardSchemes(db)

	require.NoError(t, err)
	assert.Zero(t, hosts)
	assert.Zero(t, locations)
	assert.True(t, forwardSchemeMarkerExists(t, db))
}

func TestForwardSchemeRestoreFixup_ResetsPreMarkerBackup(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)
	seedSchemeHost(t, db, "restored.example.com", "https")

	require.NoError(t, ForwardSchemeRestoreFixup(context.Background(), db))

	assert.Equal(t, "http", storedHostScheme(t, db, "restored.example.com"))
}

func TestForwardSchemeRestoreFixup_KeepsBackupWithMarker(t *testing.T) {
	db := setupForwardSchemeMigrationDB(t)
	_, _, err := MigrateForwardSchemes(db)
	require.NoError(t, err)
	seedSchemeHost(t, db, "kept.example.com", "https")

	require.NoError(t, ForwardSchemeRestoreFixup(context.Background(), db))

	assert.Equal(t, "https", storedHostScheme(t, db, "kept.example.com"))
}

func TestForwardSchemeRestoreFixup_ReportsFailure(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)

	require.Error(t, ForwardSchemeRestoreFixup(context.Background(), db), "missing tables must be reported to the caller")
}

// TestMigrateForwardSchemes_FailedStepChangesNothing fails each write inside the reset in turn and expects the error
// returned, every stored scheme kept and no marker, so the next start runs the reset again.
func TestMigrateForwardSchemes_FailedStepChangesNothing(t *testing.T) {
	cases := []struct {
		name   string
		op     gormfault.Op
		table  string
		nth    int
		errMsg string
	}{
		{name: "proxy host update", op: gormfault.Update, table: "proxy_hosts", errMsg: "reset proxy host forward schemes"},
		{name: "location update", op: gormfault.Update, table: "locations", errMsg: "reset location forward schemes"},
		// The first settings query is the marker check; the second is the marker lookup before it is written.
		{name: "marker write", op: gormfault.Query, table: "settings", nth: 2, errMsg: "write forward scheme migration marker"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := setupForwardSchemeMigrationDB(t)
			seedSchemeHost(t, db, "kept.example.com", "https", models.Location{
				UUID: "loc-kept", Path: "/api", ForwardHost: "api.lan", ForwardPort: 9443, ForwardScheme: "https",
			})
			gormfault.InjectNth(t, db, tc.op, tc.table, tc.nth, nil)

			hosts, locations, err := MigrateForwardSchemes(db)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errMsg)
			assert.Zero(t, hosts)
			assert.Zero(t, locations)
			assert.Equal(t, "https", storedHostScheme(t, db, "kept.example.com"))
			var loc models.Location
			require.NoError(t, db.Where("uuid = ?", "loc-kept").First(&loc).Error)
			assert.Equal(t, "https", loc.ForwardScheme)
			assert.False(t, forwardSchemeMarkerExists(t, db))
		})
	}
}

func forwardSchemeMarkerExists(t *testing.T, db *gorm.DB) bool {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", ForwardSchemeMigrationMarker).Count(&n).Error)
	return n == 1
}
