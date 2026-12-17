package services

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

const ruleSetContentA = "SecRule ARGS a id:1,deny"
const ruleSetContentB = "SecRule ARGS b id:2,deny"

func setupRuleSetSnapshotDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.SecurityRuleSet{}, &models.SecurityConfig{}))
	return db
}

// storedRuleSet reads the rule set with the given name back from the database.
func storedRuleSet(t *testing.T, db *gorm.DB, name string) models.SecurityRuleSet {
	t.Helper()
	var row models.SecurityRuleSet
	require.NoError(t, db.Where("name = ?", name).First(&row).Error)
	return row
}

// newRuleSetSnapshotService seeds one rule set "owasp" with content A and returns the service over db.
func newRuleSetSnapshotService(t *testing.T) (*SecurityService, *gorm.DB) {
	t.Helper()
	db := setupRuleSetSnapshotDB(t)
	seed := models.SecurityRuleSet{UUID: "seed-uuid", Name: "owasp", Mode: "custom", Content: ruleSetContentA, LastUpdated: time.Unix(1000, 0)}
	require.NoError(t, db.Create(&seed).Error)
	return NewSecurityService(db), db
}

func TestUpsertRuleSetAsSnapshotCreateStoresUUIDAndTime(t *testing.T) {
	t.Parallel()
	db := setupRuleSetSnapshotDB(t)
	svc := NewSecurityService(db)

	before, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "fresh", Mode: "custom", Content: ruleSetContentA})

	require.NoError(t, err)
	assert.Nil(t, before, "a created rule set replaces nothing")
	assert.NotEmpty(t, written.UUID)
	assert.False(t, written.LastUpdated.IsZero())
}

func TestUpsertRuleSetAsSnapshotEditReturnsReplacedRowAndStampsTime(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)

	before, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "owasp", Mode: "owasp", Content: ruleSetContentB})

	require.NoError(t, err)
	require.NotNil(t, before)
	assert.Equal(t, ruleSetContentA, before.Content)
	assert.Equal(t, "seed-uuid", written.UUID, "an edit keeps the stored uuid")
	assert.True(t, written.LastUpdated.After(time.Unix(1000, 0)), "an edit stamps the save time")
	assert.Equal(t, ruleSetContentB, storedRuleSet(t, db, "owasp").Content)
}

func TestUpsertRuleSetAsSnapshotRefusesEmptyContent(t *testing.T) {
	t.Parallel()
	svc, _ := newRuleSetSnapshotService(t)

	_, _, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "owasp", Content: "# only a comment"})

	assert.ErrorIs(t, err, ErrRuleSetEmpty)
}

func TestRestoreRuleSetPutsEditBack(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)
	before, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "owasp", Mode: "owasp", Content: ruleSetContentB})
	require.NoError(t, err)

	require.NoError(t, svc.RestoreRuleSet(before, written))

	back := storedRuleSet(t, db, "owasp")
	assert.Equal(t, ruleSetContentA, back.Content)
	assert.Equal(t, "custom", back.Mode)
	assert.Equal(t, int64(1000), back.LastUpdated.Unix())
}

func TestRestoreRuleSetKeepsNewerConcurrentEdit(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)
	before, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "owasp", Mode: "owasp", Content: ruleSetContentB})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("name = ?", "owasp").Update("content", "SecRule ARGS c id:3,deny").Error)

	err = svc.RestoreRuleSet(before, written)

	assert.ErrorIs(t, err, ErrRestoreSuperseded)
	assert.Equal(t, "SecRule ARGS c id:3,deny", storedRuleSet(t, db, "owasp").Content)
}

func TestRestoreRuleSetRemovesCreatedRow(t *testing.T) {
	t.Parallel()
	db := setupRuleSetSnapshotDB(t)
	svc := NewSecurityService(db)
	_, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "fresh", Content: ruleSetContentA})
	require.NoError(t, err)

	require.NoError(t, svc.RestoreRuleSet(nil, written))

	var count int64
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("name = ?", "fresh").Count(&count).Error)
	assert.Zero(t, count)
}

func TestRestoreRuleSetKeepsCreatedRowEditedSinceCreate(t *testing.T) {
	t.Parallel()
	db := setupRuleSetSnapshotDB(t)
	svc := NewSecurityService(db)
	_, written, err := svc.UpsertRuleSetAsSnapshot(&models.SecurityRuleSet{Name: "fresh", Content: ruleSetContentA})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("name = ?", "fresh").Update("content", ruleSetContentB).Error)

	err = svc.RestoreRuleSet(nil, written)

	assert.ErrorIs(t, err, ErrRestoreSuperseded)
	assert.Equal(t, ruleSetContentB, storedRuleSet(t, db, "fresh").Content)
}

func TestDeleteRuleSetAsSnapshotReturnsRemovedRowAndReinsertRestoresIt(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)
	seeded := storedRuleSet(t, db, "owasp")

	removed, err := svc.DeleteRuleSetAsSnapshot("uuid = ?", "seed-uuid")
	require.NoError(t, err)
	assert.Equal(t, seeded.ID, removed.ID)

	require.NoError(t, svc.ReinsertRuleSet(removed))

	back := storedRuleSet(t, db, "owasp")
	assert.Equal(t, seeded.ID, back.ID, "the rule set comes back with its id")
	assert.Equal(t, "seed-uuid", back.UUID, "and its uuid")
}

func TestReinsertRuleSetSupersededWhenNameIsTaken(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)
	removed, err := svc.DeleteRuleSetAsSnapshot("id = ?", storedRuleSet(t, db, "owasp").ID)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.SecurityRuleSet{UUID: "other-uuid", Name: "owasp", Content: ruleSetContentB}).Error)

	err = svc.ReinsertRuleSet(removed)

	assert.ErrorIs(t, err, ErrRestoreSuperseded)
	assert.Equal(t, "other-uuid", storedRuleSet(t, db, "owasp").UUID, "the rule set that took the name is kept")
}

func TestDeleteRuleSetAsSnapshotInUseKeepsRow(t *testing.T) {
	t.Parallel()
	svc, db := newRuleSetSnapshotService(t)
	require.NoError(t, db.Create(&models.SecurityConfig{Name: models.DefaultSecurityConfigName, WAFRulesSource: "owasp"}).Error)

	_, err := svc.DeleteRuleSetAsSnapshot("uuid = ?", "seed-uuid")

	assert.ErrorIs(t, err, ErrRuleSetInUse)
	assert.Equal(t, "owasp", storedRuleSet(t, db, "owasp").Name)
}

func TestDeleteRuleSetAsSnapshotMissingRowReportsNotFound(t *testing.T) {
	t.Parallel()
	svc, _ := newRuleSetSnapshotService(t)

	_, err := svc.DeleteRuleSetAsSnapshot("uuid = ?", "no-such-uuid")

	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))
}
