package services

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

func accessListRulesJSON(t *testing.T, cidr string) string {
	t.Helper()
	raw, err := json.Marshal([]models.AccessListRule{{CIDR: cidr, Description: "test"}})
	require.NoError(t, err)
	return string(raw)
}

func TestAccessListUpdateAsSnapshotReturnsReplacedAndStoredRows(t *testing.T) {
	t.Parallel()
	db := setupTestDB(t)
	seeded := models.AccessList{UUID: "acl-snapshot", Name: "office", Type: "whitelist", IPRules: accessListRulesJSON(t, "10.0.0.0/8"), Enabled: true}
	require.NoError(t, db.Create(&seeded).Error)
	svc := NewAccessListService(db)

	before, written, err := svc.UpdateAsSnapshot(seeded.ID, &models.AccessList{
		Name: "renamed", Type: "whitelist", IPRules: accessListRulesJSON(t, "192.168.0.0/16"), Enabled: true,
	})

	require.NoError(t, err)
	assert.Equal(t, "office", before.Name)
	assert.Equal(t, "renamed", written.Name)
	assert.Equal(t, seeded.UUID, written.UUID, "an update keeps the stored uuid")
}

func TestAccessListRestoreUpdatedPutsBeforeBack(t *testing.T) {
	t.Parallel()
	db := setupTestDB(t)
	seeded := models.AccessList{UUID: "acl-restore", Name: "office", Type: "whitelist", IPRules: accessListRulesJSON(t, "10.0.0.0/8"), Enabled: true}
	require.NoError(t, db.Create(&seeded).Error)
	svc := NewAccessListService(db)
	before, written, err := svc.UpdateAsSnapshot(seeded.ID, &models.AccessList{
		Name: "renamed", Type: "whitelist", IPRules: accessListRulesJSON(t, "192.168.0.0/16"), Enabled: true,
	})
	require.NoError(t, err)

	require.NoError(t, svc.RestoreUpdated(before, written))

	var back models.AccessList
	require.NoError(t, db.First(&back, seeded.ID).Error)
	assert.Equal(t, "office", back.Name)
}

func TestAccessListUpdateAsSnapshotMissingListReportsNotFound(t *testing.T) {
	t.Parallel()
	svc := NewAccessListService(setupTestDB(t))

	_, _, err := svc.UpdateAsSnapshot(9999, &models.AccessList{Name: "ghost", Type: "whitelist", Enabled: true})

	assert.ErrorIs(t, err, ErrAccessListNotFound)
}
