package services

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
)

// newDeleteRecordsTestService returns a BackupService whose BackupDir sits in
// a temp directory, backed by a migrated in-memory database.
func newDeleteRecordsTestService(t *testing.T) (*BackupService, *gorm.DB) {
	t.Helper()
	db := openRemoteTargetDeleteDB(t)
	cfg := &config.Config{DatabasePath: filepath.Join(t.TempDir(), "charon.db")}
	return NewBackupService(cfg, db, nil), db
}

// writeBackupFileForTest places an archive named filename in svc.BackupDir.
func writeBackupFileForTest(t *testing.T, svc *BackupService, filename string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(svc.BackupDir, filename), []byte("archive"), 0o600))
}

// TestDeleteBackupAndRecords_RemovesFileRecordAndRemoteCopies covers the happy
// path: the archive, its BackupRecord and every BackupRemoteCopy row go, while
// an unrelated record and its copy stay.
func TestDeleteBackupAndRecords_RemovesFileRecordAndRemoteCopies(t *testing.T) {
	svc, db := newDeleteRecordsTestService(t)

	target := models.RemoteStorageTarget{UUID: uuid.NewString(), Name: "nas", Type: "webdav"}
	require.NoError(t, db.Create(&target).Error)

	doomed := models.BackupRecord{UUID: uuid.NewString(), Filename: "doomed.zip"}
	require.NoError(t, db.Create(&doomed).Error)
	require.NoError(t, db.Create(&models.BackupRemoteCopy{BackupRecordID: doomed.ID, RemoteTargetID: target.ID}).Error)
	writeBackupFileForTest(t, svc, "doomed.zip")

	keep := models.BackupRecord{UUID: uuid.NewString(), Filename: "keep.zip"}
	require.NoError(t, db.Create(&keep).Error)
	require.NoError(t, db.Create(&models.BackupRemoteCopy{BackupRecordID: keep.ID, RemoteTargetID: target.ID}).Error)
	writeBackupFileForTest(t, svc, "keep.zip")

	require.NoError(t, svc.DeleteBackupAndRecords("doomed.zip"))

	_, err := os.Stat(filepath.Join(svc.BackupDir, "doomed.zip"))
	assert.True(t, errors.Is(err, fs.ErrNotExist), "archive should be removed")

	var records []models.BackupRecord
	require.NoError(t, db.Find(&records).Error)
	require.Len(t, records, 1)
	assert.Equal(t, "keep.zip", records[0].Filename)

	var copies []models.BackupRemoteCopy
	require.NoError(t, db.Find(&copies).Error)
	require.Len(t, copies, 1)
	assert.Equal(t, keep.ID, copies[0].BackupRecordID)

	_, err = os.Stat(filepath.Join(svc.BackupDir, "keep.zip"))
	assert.NoError(t, err, "unrelated archive should be untouched")
}

// TestDeleteBackupAndRecords_FileOnlyWithoutDatabase removes the archive when
// no database is attached and never touches records.
func TestDeleteBackupAndRecords_FileOnlyWithoutDatabase(t *testing.T) {
	cfg := &config.Config{DatabasePath: filepath.Join(t.TempDir(), "charon.db")}
	svc := NewBackupService(cfg, nil, nil)
	writeBackupFileForTest(t, svc, "orphan.zip")

	require.NoError(t, svc.DeleteBackupAndRecords("orphan.zip"))

	_, err := os.Stat(filepath.Join(svc.BackupDir, "orphan.zip"))
	assert.True(t, errors.Is(err, fs.ErrNotExist))
}

// TestDeleteBackupAndRecords_MissingFileReturnsNotExist checks that a missing
// archive surfaces an error wrapping fs.ErrNotExist (the handler maps it to 404)
// and leaves the record in place, because file removal runs first.
func TestDeleteBackupAndRecords_MissingFileReturnsNotExist(t *testing.T) {
	svc, db := newDeleteRecordsTestService(t)
	record := models.BackupRecord{UUID: uuid.NewString(), Filename: "gone.zip"}
	require.NoError(t, db.Create(&record).Error)

	err := svc.DeleteBackupAndRecords("gone.zip")
	require.Error(t, err)
	assert.True(t, os.IsNotExist(err), "expected a not-exist error, got %v", err)

	var count int64
	require.NoError(t, db.Model(&models.BackupRecord{}).Where("filename = ?", "gone.zip").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

// TestDeleteBackupAndRecords_RejectsPathTraversal ensures a filename carrying
// directory components is refused and nothing outside BackupDir is removed.
func TestDeleteBackupAndRecords_RejectsPathTraversal(t *testing.T) {
	svc, _ := newDeleteRecordsTestService(t)
	outside := filepath.Join(filepath.Dir(svc.BackupDir), "outside.zip")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))

	err := svc.DeleteBackupAndRecords("../outside.zip")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal")

	_, statErr := os.Stat(outside)
	assert.NoError(t, statErr, "file outside the backup directory must not be removed")
}
