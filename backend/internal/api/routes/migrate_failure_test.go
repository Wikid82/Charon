package routes

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openMigrateFailureDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "charon.db")), &gorm.Config{})
	require.NoError(t, err)
	return db
}

// A schema change that AutoMigrate cannot apply is reported with the step that failed.
func TestMigrateModels_AutoMigrateFailureIsReported(t *testing.T) {
	db := openMigrateFailureDB(t)
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:fail_ddl", func(tx *gorm.DB) {
		_ = tx.AddError(errors.New("injected ddl failure"))
	}))

	err := migrateModels(db)
	assert.ErrorContains(t, err, "auto migrate")
	assert.ErrorContains(t, err, "injected ddl failure")
}

// The one-time country-list upgrade runs when the local network column is new. A failure there stops the migration.
func TestMigrateModels_CountryListUpgradeFailureStopsTheMigration(t *testing.T) {
	db := openMigrateFailureDB(t)
	// An access list table from before the local network column existed makes the upgrade step run. The upgrade reads
	// the management set from the settings table.
	require.NoError(t, db.Exec("CREATE TABLE access_lists (id INTEGER PRIMARY KEY, uuid TEXT, name TEXT)").Error)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_country_upgrade", func(tx *gorm.DB) {
		if tx.Statement.Table == "settings" {
			_ = tx.AddError(errors.New("injected country list read failure"))
		}
	}))

	err := migrateModels(db)
	assert.ErrorContains(t, err, "keep management country lists excluding local network")
	assert.ErrorContains(t, err, "injected country list read failure")
}
