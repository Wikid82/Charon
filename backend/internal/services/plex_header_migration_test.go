package services

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil"
)

const plexTemplateAdvancedConfig = `[{"handler":"headers","request":{"set":{` +
	`"X-Plex-Client-Identifier":["{http.request.header.X-Plex-Client-Identifier}"],` +
	`"X-Plex-Token":["{http.request.header.X-Plex-Token}"],` +
	`"X-Real-IP":["{http.vars.client_ip}"]}}}]`

func setupPlexHeaderMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(testutil.LegacyMemoryDSN(t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.ProxyHost{}, &models.Setting{}))
	return db
}

// seedPlexHost writes a proxy host straight to the database with the given application and advanced config.
func seedPlexHost(t *testing.T, db *gorm.DB, domain, application, advanced string) {
	t.Helper()
	host := models.ProxyHost{
		UUID: "uuid-" + domain, DomainNames: domain, ForwardHost: "plex.lan", ForwardPort: 32400,
		ForwardScheme: "http", Enabled: true, Application: application, AdvancedConfig: advanced,
	}
	require.NoError(t, db.Create(&host).Error)
}

func storedAdvancedConfig(t *testing.T, db *gorm.DB, domain string) string {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", domain).First(&host).Error)
	return host.AdvancedConfig
}

func TestMigratePlexEmptyHeaders_StripsTemplateHeaderKeepsOthers(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "plex.example.com", "plex", plexTemplateAdvancedConfig)

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(1), changed)
	assert.JSONEq(t, `[{"handler":"headers","request":{"set":{"X-Real-IP":["{http.vars.client_ip}"]}}}]`,
		storedAdvancedConfig(t, db, "plex.example.com"))
}

func TestMigratePlexEmptyHeaders_KeepsUserAddedHandlers(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	advanced := `[{"handler":"encode","encodings":{"gzip":{}}},` +
		`{"handler":"headers","request":{"set":{"X-Plex-Client-Identifier":["{http.request.header.X-Plex-Client-Identifier}"]}}}]`
	seedPlexHost(t, db, "mixed.example.com", "plex", advanced)

	_, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	// The bad headers handler becomes a no-op and is dropped; the encode handler stays intact.
	assert.JSONEq(t, `[{"handler":"encode","encodings":{"gzip":{}}}]`, storedAdvancedConfig(t, db, "mixed.example.com"))
}

func TestMigratePlexEmptyHeaders_EmptyResultStoresEmptyString(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "only.example.com", "plex",
		`[{"handler":"headers","request":{"set":{"X-Plex-Token":["{http.request.header.X-Plex-Token}"]}}}]`)

	_, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Empty(t, storedAdvancedConfig(t, db, "only.example.com"))
}

func TestMigratePlexEmptyHeaders_SingleObjectForm(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "object.example.com", "none",
		`{"handler":"headers","request":{"set":{"X-Plex-Device":"{http.request.header.X-Plex-Device}"}}}`)

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(1), changed)
	assert.Empty(t, storedAdvancedConfig(t, db, "object.example.com"))
}

func TestMigratePlexEmptyHeaders_PreservesCustomValues(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	custom := `[{"handler":"headers","request":{"set":{"X-Plex-Client-Identifier":["my-fixed-id"]}}}]`
	seedPlexHost(t, db, "custom.example.com", "plex", custom)

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(0), changed)
	assert.JSONEq(t, custom, storedAdvancedConfig(t, db, "custom.example.com"))
}

func TestMigratePlexEmptyHeaders_UntouchedWithoutBadHeader(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	clean := `[{"handler":"headers","request":{"set":{"X-Real-IP":["{http.vars.client_ip}"]}}}]`
	seedPlexHost(t, db, "clean.example.com", "plex", clean)
	seedPlexHost(t, db, "none.example.com", "none", "")

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(0), changed)
	assert.Equal(t, clean, storedAdvancedConfig(t, db, "clean.example.com"))
}

func TestMigratePlexEmptyHeaders_MalformedJSONIsSkipped(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "broken.example.com", "plex", `[{"handler":`)
	seedPlexHost(t, db, "good.example.com", "plex", plexTemplateAdvancedConfig)

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(1), changed)
	assert.Equal(t, `[{"handler":`, storedAdvancedConfig(t, db, "broken.example.com"))
}

func TestMigratePlexEmptyHeaders_LeavesUpdatedAtAlone(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "time.example.com", "plex", plexTemplateAdvancedConfig)
	past := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("domain_names = ?", "time.example.com").
		UpdateColumn("updated_at", past).Error)

	_, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	var host models.ProxyHost
	require.NoError(t, db.Where("domain_names = ?", "time.example.com").First(&host).Error)
	assert.True(t, host.UpdatedAt.Equal(past), "updated_at changed to %s", host.UpdatedAt)
}

func TestMigratePlexEmptyHeaders_RunsOnlyOnce(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "once.example.com", "plex", plexTemplateAdvancedConfig)

	first, err := MigratePlexEmptyHeaders(db)
	require.NoError(t, err)
	require.Equal(t, int64(1), first)

	// A user re-adds the placeholder after the migration; the marker keeps the second run from touching it.
	reintroduced := `[{"handler":"headers","request":{"set":{"X-Plex-Token":["{http.request.header.X-Plex-Token}"]}}}]`
	require.NoError(t, db.Model(&models.ProxyHost{}).Where("domain_names = ?", "once.example.com").
		UpdateColumn("advanced_config", reintroduced).Error)

	second, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(0), second)
	assert.Equal(t, reintroduced, storedAdvancedConfig(t, db, "once.example.com"))
}

func TestMigratePlexEmptyHeaders_FreshDatabaseWritesMarker(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)

	changed, err := MigratePlexEmptyHeaders(db)

	require.NoError(t, err)
	assert.Equal(t, int64(0), changed)
	var markers int64
	require.NoError(t, db.Model(&models.Setting{}).Where("key = ?", PlexHeaderMigrationMarker).Count(&markers).Error)
	assert.Equal(t, int64(1), markers)
}

func TestPlexHeaderRestoreFixup_CleansPreMarkerBackup(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	seedPlexHost(t, db, "restored.example.com", "plex", plexTemplateAdvancedConfig)

	require.NoError(t, PlexHeaderRestoreFixup(context.Background(), db))

	assert.JSONEq(t, `[{"handler":"headers","request":{"set":{"X-Real-IP":["{http.vars.client_ip}"]}}}]`,
		storedAdvancedConfig(t, db, "restored.example.com"))
}

func TestPlexHeaderRestoreFixup_ReturnsErrorWhenDatabaseFails(t *testing.T) {
	db := setupPlexHeaderMigrationDB(t)
	require.NoError(t, db.Migrator().DropTable(&models.Setting{}))

	err := PlexHeaderRestoreFixup(context.Background(), db)

	require.Error(t, err)
}
