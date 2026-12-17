package services

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/testutil/gormfault"
)

// sentProbe has one defaulted field of each kind the create helper handles, one field without a default and one field
// that is not serialised.
type sentProbe struct {
	ID      uint   `gorm:"primaryKey"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled" gorm:"default:true"`
	Mode    string `json:"mode" gorm:"default:block"`
	Count   int    `json:"count" gorm:"default:5"`
	Plain   bool   `json:"plain"`
	Hidden  string `json:"-" gorm:"default:hidden"`
}

// newSentProbeDB opens an in-memory database with the probe table.
func newSentProbeDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:create_sent_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&sentProbe{}))
	return db
}

// TestSentDefaultColumns_ListsSentDefaultedFieldsOnly describes the column list: only defaulted fields the client sent
// are listed, a kind filter narrows it, and a field that is not serialised is never listed.
func TestSentDefaultColumns_ListsSentDefaultedFieldsOnly(t *testing.T) {
	db := newSentProbeDB(t)

	all, err := SentDefaultColumns(db, &sentProbe{}, []string{"enabled", "mode", "count", "plain", "name", "-", "missing"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"enabled", "mode", "count"}, all)

	bools, err := SentDefaultColumns(db, &sentProbe{}, []string{"enabled", "mode", "count"}, reflect.Bool)
	require.NoError(t, err)
	assert.Equal(t, []string{"enabled"}, bools)

	none, err := SentDefaultColumns(db, &sentProbe{}, nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

// TestSentDefaultColumns_SchemaErrorIsReturned describes a model that cannot be parsed as a schema.
func TestSentDefaultColumns_SchemaErrorIsReturned(t *testing.T) {
	db := newSentProbeDB(t)

	_, err := SentDefaultColumns(db, 42, []string{"enabled"})

	require.Error(t, err)
}

// TestJSONFieldName_SkipsUnserialisedFields describes the JSON name lookup used by the column list.
func TestJSONFieldName_SkipsUnserialisedFields(t *testing.T) {
	db := newSentProbeDB(t)
	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(&sentProbe{}))

	assert.Equal(t, "enabled", jsonFieldName(stmt.Schema.LookUpField("enabled")))
	assert.Equal(t, "", jsonFieldName(stmt.Schema.LookUpField("hidden")))
}

// TestCreateKeepingSent_StoresSentValuesInRowAndStruct describes the stored-as-sent rule: false, "" and 0 that the
// client sent replace the defaults in the row and in the struct; a column that was not sent keeps its default.
func TestCreateKeepingSent_StoresSentValuesInRowAndStruct(t *testing.T) {
	db := newSentProbeDB(t)
	probe := sentProbe{Name: "sent", Enabled: false, Mode: "", Count: 0}

	require.NoError(t, CreateKeepingSent(db, &probe, []string{"enabled", "mode", "count"}))

	assert.False(t, probe.Enabled)
	assert.Equal(t, "", probe.Mode)
	assert.Equal(t, 0, probe.Count)
	var stored sentProbe
	require.NoError(t, db.First(&stored, probe.ID).Error)
	assert.False(t, stored.Enabled)
	assert.Equal(t, "", stored.Mode)
	assert.Equal(t, 0, stored.Count)
}

// TestCreateKeepingSent_UnsentColumnsKeepTheirDefault describes a column the client did not send: GORM's default applies
// to it, as it does without the helper.
func TestCreateKeepingSent_UnsentColumnsKeepTheirDefault(t *testing.T) {
	db := newSentProbeDB(t)
	probe := sentProbe{Name: "unsent", Enabled: false}

	require.NoError(t, CreateKeepingSent(db, &probe, nil))

	var stored sentProbe
	require.NoError(t, db.First(&stored, probe.ID).Error)
	assert.True(t, stored.Enabled, "without a sent column the default still applies")
}

// TestCreateKeepingSent_IgnoresColumnsOutsideTheSchema describes a sent column the model does not have: it is skipped and
// the row is created.
func TestCreateKeepingSent_IgnoresColumnsOutsideTheSchema(t *testing.T) {
	db := newSentProbeDB(t)
	probe := sentProbe{Name: "unknown-column"}

	require.NoError(t, CreateKeepingSent(db, &probe, []string{"no_such_column"}))

	assert.NotZero(t, probe.ID)
}

// TestCreateKeepingSent_ErrorsAreReturned describes the failure paths: a schema that cannot be parsed, an insert that
// fails, and a restore write that fails.
func TestCreateKeepingSent_ErrorsAreReturned(t *testing.T) {
	t.Run("schema", func(t *testing.T) {
		db := newSentProbeDB(t)
		require.Error(t, CreateKeepingSent(db, 42, []string{"enabled"}))
	})
	t.Run("insert", func(t *testing.T) {
		db, err := gorm.Open(sqlite.Open("file:create_sent_no_table?mode=memory&cache=shared"), &gorm.Config{})
		require.NoError(t, err)
		probe := sentProbe{Name: "no-table"}
		require.Error(t, CreateKeepingSent(db, &probe, []string{"enabled"}))
	})
	t.Run("restore", func(t *testing.T) {
		db := newSentProbeDB(t)
		gormfault.InjectNth(t, db, gormfault.Update, "sent_probes", 1, nil)
		probe := sentProbe{Name: "restore-fails", Enabled: false}
		require.Error(t, CreateKeepingSent(db, &probe, []string{"enabled"}))
	})
}

// dupDefaultsProbe has a primary key, an auto-increment column with a default, two auto-timestamps and one plain defaulted
// column. Only the plain defaulted column is restorable.
type dupDefaultsProbe struct {
	ID        uint      `gorm:"primaryKey"`
	Serial    int       `gorm:"autoIncrement;default:9"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
	Flag      bool      `json:"flag" gorm:"default:true"`
	Name      string    `json:"name"`
}

// pkDefaultProbe has a defaulted primary key that is serialised, so a JSON-name lookup alone would list it.
type pkDefaultProbe struct {
	ID   uint `json:"id" gorm:"primaryKey;default:3"`
	Flag bool `json:"flag" gorm:"default:true"`
}

// TestAllDefaultColumns_ExcludesPrimaryKeyAndAutoColumns describes the predicate on a probe: primary key, auto-increment
// and auto-timestamp columns are never listed, even when they carry a default.
func TestAllDefaultColumns_ExcludesPrimaryKeyAndAutoColumns(t *testing.T) {
	db := newSentProbeDB(t)

	cols, err := AllDefaultColumns(db, &dupDefaultsProbe{})

	require.NoError(t, err)
	assert.Equal(t, []string{"flag"}, cols)
}

// TestAllDefaultColumns_ProxyHostListsRestorableDefaults describes the real ProxyHost list and that its primary key is
// absent. Serialisation does not matter: a field tagged json:"-" is still listed when it has a default.
func TestAllDefaultColumns_ProxyHostListsRestorableDefaults(t *testing.T) {
	db := newSentProbeDB(t)

	cols, err := AllDefaultColumns(db, &models.ProxyHost{})

	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"path_prefix", "forward_scheme", "ssl_forced", "http2_support", "hsts_enabled", "hsts_subdomains",
		"block_exploits", "block_exploits_monitor", "websocket_support", "application", "enabled", "forward_auth_enabled",
		"basic_auth_enabled", "basic_auth_username", "basic_auth_password_hash", "waf_disabled",
		"security_headers_enabled", "enable_standard_headers", "use_dns_challenge",
	}, cols)
	assert.NotContains(t, cols, "id")
}

// TestAllDefaultColumns_LocationAndIconLists describes the Location list (forward_scheme only, no primary key) and the
// icon list (no defaults at all).
func TestAllDefaultColumns_LocationAndIconLists(t *testing.T) {
	db := newSentProbeDB(t)

	locationCols, err := AllDefaultColumns(db, &models.Location{})
	require.NoError(t, err)
	assert.Equal(t, []string{"forward_scheme"}, locationCols)

	iconCols, err := AllDefaultColumns(db, &models.ProxyHostIcon{})
	require.NoError(t, err)
	assert.Empty(t, iconCols)
}

// TestAllDefaultColumns_SchemaErrorIsReturned describes a model that cannot be parsed as a schema.
func TestAllDefaultColumns_SchemaErrorIsReturned(t *testing.T) {
	db := newSentProbeDB(t)

	_, err := AllDefaultColumns(db, 42)

	require.Error(t, err)
}

// TestSentDefaultColumns_NeverReturnsPrimaryKey describes the hardened SentDefaultColumns: a defaulted, serialised primary
// key is not listed even when the client sent its JSON name.
func TestSentDefaultColumns_NeverReturnsPrimaryKey(t *testing.T) {
	db := newSentProbeDB(t)

	cols, err := SentDefaultColumns(db, &pkDefaultProbe{}, []string{"id", "flag"})

	require.NoError(t, err)
	assert.Equal(t, []string{"flag"}, cols)
}

// TestCreateKeepingSent_LocationKeepsSentEmptyScheme describes the restore path with the real Location list: an empty
// forward scheme that the client sent is stored as sent, and the row gets a non-zero ID.
func TestCreateKeepingSent_LocationKeepsSentEmptyScheme(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:create_sent_location_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Location{}))
	loc := models.Location{UUID: "loc-keep-sent", ProxyHostID: 1, Path: "/a", ForwardScheme: ""}
	cols, err := AllDefaultColumns(db, &models.Location{})
	require.NoError(t, err)

	require.NoError(t, CreateKeepingSent(db, &loc, cols))

	assert.NotZero(t, loc.ID)
	var stored models.Location
	require.NoError(t, db.First(&stored, loc.ID).Error)
	assert.Equal(t, "", stored.ForwardScheme)
}
