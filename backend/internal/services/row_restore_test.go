package services

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/models"
)

func setupRowRestoreDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.SecurityRuleSet{}, &models.AccessList{}))
	return db
}

// seedRuleSet stores a rule set and returns the row as the database holds it, so comparisons against stored state
// see the same values a restore would read back.
func seedRuleSet(t *testing.T, db *gorm.DB, name, content string) models.SecurityRuleSet {
	t.Helper()
	row := models.SecurityRuleSet{UUID: name + "-uuid", Name: name, Mode: "custom", Content: content, LastUpdated: time.Unix(1000, 0)}
	require.NoError(t, db.Create(&row).Error)
	stored, err := readRow[models.SecurityRuleSet](db, row.ID)
	require.NoError(t, err)
	return stored
}

// timedRow has the bookkeeping timestamps storedRowState clears, and one domain timestamp it keeps.
type timedRow struct {
	Name        string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	LastUpdated time.Time
}

func TestStoredRowStateClearsTimestampsOnly(t *testing.T) {
	t.Parallel()
	row := timedRow{Name: "owasp", CreatedAt: time.Unix(5, 0), UpdatedAt: time.Unix(6, 0), LastUpdated: time.Unix(7, 0)}
	state := storedRowState(row)
	assert.True(t, state.CreatedAt.IsZero())
	assert.True(t, state.UpdatedAt.IsZero())
	assert.Equal(t, time.Unix(7, 0), state.LastUpdated, "a domain timestamp is part of the stored state")
	assert.Equal(t, "owasp", state.Name)
	assert.Equal(t, time.Unix(5, 0), row.CreatedAt, "the caller's copy is not modified")
}

func TestStoredRowStateLeavesNonStructValues(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 42, storedRowState(42))
}

func TestReadRowReportsMissingRow(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	_, err := readRow[models.SecurityRuleSet](db, 99)
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))
}

func TestUpdateRowAsSnapshotReturnsBeforeAndWritten(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "edit-me", "SecRule one")

	before, written, err := UpdateRowAsSnapshot[models.SecurityRuleSet](db, seeded.ID, func(tx *gorm.DB) error {
		return tx.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Update("content", "SecRule two").Error
	})
	require.NoError(t, err)
	assert.Equal(t, "SecRule one", before.Content)
	assert.Equal(t, "SecRule two", written.Content)
}

func TestUpdateRowAsSnapshotPropagatesWriteError(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "write-fails", "SecRule one")
	boom := errors.New("write failed")

	_, _, err := UpdateRowAsSnapshot[models.SecurityRuleSet](db, seeded.ID, func(_ *gorm.DB) error { return boom })
	assert.ErrorIs(t, err, boom)
}

func TestUpdateRowAsSnapshotReportsMissingRow(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	_, _, err := UpdateRowAsSnapshot[models.SecurityRuleSet](db, 404, func(_ *gorm.DB) error { return nil })
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))
}

func TestCreateRowAsSnapshotReturnsStoredRow(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	written, err := CreateRowAsSnapshot[models.AccessList](db, func(tx *gorm.DB) (uint, error) {
		row := models.AccessList{UUID: "list-uuid", Name: "office", Type: "whitelist"}
		if createErr := tx.Create(&row).Error; createErr != nil {
			return 0, createErr
		}
		return row.ID, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "office", written.Name)
	assert.NotZero(t, written.ID)
}

func TestCreateRowAsSnapshotPropagatesCreateError(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	boom := errors.New("create failed")
	_, err := CreateRowAsSnapshot[models.AccessList](db, func(_ *gorm.DB) (uint, error) { return 0, boom })
	assert.ErrorIs(t, err, boom)
}

func TestDeleteRowAsSnapshotRemovesRowAfterCheck(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "removable", "SecRule one")

	before, err := DeleteRowAsSnapshot(db, "id = ?", seeded.ID, func(_ *gorm.DB, _ models.SecurityRuleSet) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, "removable", before.Name)

	var count int64
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestDeleteRowAsSnapshotKeepsRowWhenCheckRefuses(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "guarded", "SecRule one")
	refused := errors.New("in use")

	_, err := DeleteRowAsSnapshot(db, "id = ?", seeded.ID, func(_ *gorm.DB, _ models.SecurityRuleSet) error { return refused })
	assert.ErrorIs(t, err, refused)

	var count int64
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestRestoreRowIfUnchangedPutsBeforeBack(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "restorable", "SecRule one")
	before, written, err := UpdateRowAsSnapshot[models.SecurityRuleSet](db, seeded.ID, func(tx *gorm.DB) error {
		return tx.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Update("content", "SecRule two").Error
	})
	require.NoError(t, err)

	require.NoError(t, RestoreRowIfUnchanged(db, seeded.ID, before, written))

	after, err := readRow[models.SecurityRuleSet](db, seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, "SecRule one", after.Content)
}

func TestRestoreRowIfUnchangedKeepsNewerEdit(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "superseded", "SecRule one")
	before, written, err := UpdateRowAsSnapshot[models.SecurityRuleSet](db, seeded.ID, func(tx *gorm.DB) error {
		return tx.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Update("content", "SecRule two").Error
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("id = ?", seeded.ID).Update("content", "SecRule three").Error)

	err = RestoreRowIfUnchanged(db, seeded.ID, before, written)
	assert.ErrorIs(t, err, ErrRestoreSuperseded)

	after, err := readRow[models.SecurityRuleSet](db, seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, "SecRule three", after.Content)
}

func TestRemoveRowIfUnchangedDeletesCreatedRow(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	created := seedRuleSet(t, db, "created", "SecRule one")

	require.NoError(t, RemoveRowIfUnchanged(db, created.ID, created))

	_, err := readRow[models.SecurityRuleSet](db, created.ID)
	assert.True(t, errors.Is(err, gorm.ErrRecordNotFound))
}

func TestRemoveRowIfUnchangedSupersededWhenMissing(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	created := seedRuleSet(t, db, "already-gone", "SecRule one")
	require.NoError(t, db.Delete(&models.SecurityRuleSet{}, created.ID).Error)

	assert.ErrorIs(t, RemoveRowIfUnchanged(db, created.ID, created), ErrRestoreSuperseded)
}

func TestRemoveRowIfUnchangedSupersededWhenEdited(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	created := seedRuleSet(t, db, "edited", "SecRule one")
	require.NoError(t, db.Model(&models.SecurityRuleSet{}).Where("id = ?", created.ID).Update("content", "SecRule two").Error)

	assert.ErrorIs(t, RemoveRowIfUnchanged(db, created.ID, created), ErrRestoreSuperseded)

	_, err := readRow[models.SecurityRuleSet](db, created.ID)
	assert.NoError(t, err, "an edited row is kept")
}

func TestReinsertRowRestoresDeletedRowWithSameID(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "reinserted", "SecRule one")
	before, err := DeleteRowAsSnapshot(db, "id = ?", seeded.ID, func(_ *gorm.DB, _ models.SecurityRuleSet) error { return nil })
	require.NoError(t, err)

	require.NoError(t, ReinsertRow(db, "row", before, func(_ *gorm.DB, _ *models.SecurityRuleSet) error { return nil }))

	back, err := readRow[models.SecurityRuleSet](db, seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, seeded.UUID, back.UUID)
	assert.Equal(t, "SecRule one", back.Content)
}

func TestReinsertRowRunsCheckBeforeInsert(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "claimed", "SecRule one")
	before, err := DeleteRowAsSnapshot(db, "id = ?", seeded.ID, func(_ *gorm.DB, _ models.SecurityRuleSet) error { return nil })
	require.NoError(t, err)

	err = ReinsertRow(db, "row", before, func(_ *gorm.DB, _ *models.SecurityRuleSet) error {
		return ErrRestoreSuperseded
	})
	assert.ErrorIs(t, err, ErrRestoreSuperseded)

	_, readErr := readRow[models.SecurityRuleSet](db, seeded.ID)
	assert.True(t, errors.Is(readErr, gorm.ErrRecordNotFound), "a refused reinsert writes nothing")
}

func TestReinsertRowAppliesCheckAdjustments(t *testing.T) {
	t.Parallel()
	db := setupRowRestoreDB(t)
	seeded := seedRuleSet(t, db, "adjusted", "SecRule one")
	before, err := DeleteRowAsSnapshot(db, "id = ?", seeded.ID, func(_ *gorm.DB, _ models.SecurityRuleSet) error { return nil })
	require.NoError(t, err)

	err = ReinsertRow(db, "row", before, func(_ *gorm.DB, row *models.SecurityRuleSet) error {
		row.Mode = "owasp"
		return nil
	})
	require.NoError(t, err)

	back, err := readRow[models.SecurityRuleSet](db, seeded.ID)
	require.NoError(t, err)
	assert.Equal(t, "owasp", back.Mode)
}
