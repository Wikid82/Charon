package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestOpenTestDB checks that the handler database opens with the CrowdSec whitelist table migrated.
func TestOpenTestDB(t *testing.T) {
	db := OpenTestDB(t)
	require.NotNil(t, db, "OpenTestDB should return non-nil DB")

	assert.True(t, db.Migrator().HasTable(&models.CrowdSecWhitelist{}), "whitelist table should be migrated")
	var result int
	require.NoError(t, db.Raw("SELECT 1").Scan(&result).Error)
	assert.Equal(t, 1, result)
}

// TestOpenTestDBWithMigrations_MultipleModels checks that every handler model has its table.
func TestOpenTestDBWithMigrations_MultipleModels(t *testing.T) {
	db := OpenTestDBWithMigrations(t)
	require.NotNil(t, db)

	for _, model := range handlerModels {
		assert.True(t, db.Migrator().HasTable(model), "table for %T should be migrated", model)
	}
}
