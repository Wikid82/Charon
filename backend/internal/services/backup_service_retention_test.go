package services

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/styxworks/charon/backend/internal/crypto"
	"github.com/styxworks/charon/backend/internal/models"
)

// newRetentionTestService returns a DB-backed service with the real archive
// pipeline, so retention runs exactly as it does in production (GitHub #2127).
func newRetentionTestService(t *testing.T) *BackupService {
	t.Helper()
	enc, err := crypto.NewEncryptionService(testEncryptionKeyBase64(t))
	require.NoError(t, err)
	return newOptionsTestService(t, enc)
}

func setRetentionCount(t *testing.T, svc *BackupService, count int) {
	t.Helper()
	require.NoError(t, upsertBackupSetting(svc.db, SettingKeyBackupRetentionCount, strconv.Itoa(count), "int"))
}

// seedBackup writes an empty archive dated modTime. A non-empty recordType
// also persists its BackupRecord; an empty one leaves the file unrecorded.
func seedBackup(t *testing.T, svc *BackupService, filename, recordType string, modTime time.Time) *models.BackupRecord {
	t.Helper()
	require.NoError(t, os.MkdirAll(svc.BackupDir, 0o700))
	writeEmptyBackupFile(t, svc.BackupDir, filename, modTime)
	if recordType == "" {
		return nil
	}
	record := &models.BackupRecord{UUID: uuid.NewString(), Filename: filename, Type: recordType, Status: "completed"}
	require.NoError(t, svc.db.Create(record).Error)
	return record
}

func seedDatedBackups(t *testing.T, svc *BackupService, prefix, recordType string, count int) []string {
	t.Helper()
	names := make([]string, 0, count)
	for i := 0; i < count; i++ {
		filename := fmt.Sprintf("backup_%s_%d.zip", prefix, i)
		seedBackup(t, svc, filename, recordType, time.Date(2020, 1, i+1, 0, 0, 0, 0, time.UTC))
		names = append(names, filename)
	}
	return names
}

func listedFilenames(t *testing.T, svc *BackupService) []string {
	t.Helper()
	backups, err := svc.ListBackups()
	require.NoError(t, err)
	names := make([]string, 0, len(backups))
	for _, b := range backups {
		names = append(names, b.Filename)
	}
	return names
}

func fileExists(svc *BackupService, filename string) bool {
	_, err := os.Stat(filepath.Join(svc.BackupDir, filename))
	return err == nil
}

// countingCleanup replaces the cleanupOld seam with a stub that records each
// requested keep count and reports no deletions.
func countingCleanup(svc *BackupService) *[]int {
	var keeps []int
	svc.cleanupOld = func(keep int) (int, error) {
		keeps = append(keeps, keep)
		return 0, nil
	}
	return &keeps
}

func TestRetention_ConfiguredCountHonoured(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 2)

	for i := 0; i < 3; i++ {
		createManualBackupForTest(t, svc)
	}

	assert.Len(t, listedFilenames(t, svc), 2, "the configured retention count of 2 must be honoured after each backup")
}

func TestRetention_ManualJobPrunes(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 2)

	for i := 0; i < 3; i++ {
		job, err := svc.StartCreateBackupJob(BackupOptions{Type: "manual"}, RequestAuditInfo{})
		require.NoError(t, err)
		svc.WaitForJobs()
		finished, err := svc.GetBackupJob(job.UUID)
		require.NoError(t, err)
		require.Equal(t, "completed", finished.Status)
	}

	assert.Len(t, listedFilenames(t, svc), 2, "the async manual job must prune to the configured count")
}

func TestRetention_PreDeleteTriggersRegularPruneButIsNotCounted(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 2)

	seeded := seedDatedBackups(t, svc, "manual_old", "manual", 3)
	_, err := svc.CreateAutomaticBackup("pre_delete")
	require.NoError(t, err)

	assert.False(t, fileExists(svc, seeded[0]), "the oldest regular backup must be pruned once the regular set exceeds the count")
	assert.Len(t, listedFilenames(t, svc), 3, "two regular backups plus the pre_delete backup must remain")
}

func TestRetention_PreDeleteNotCountedAmongRegular(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 2)

	seeded := seedDatedBackups(t, svc, "manual_at_cap", "manual", 2)
	_, err := svc.CreateAutomaticBackup("pre_delete")
	require.NoError(t, err)

	for _, filename := range seeded {
		assert.True(t, fileExists(svc, filename), "a pre_delete backup must not count toward the regular retention count")
	}
}

func TestRetention_EightPreDeleteLeaveSevenAndSpareRegular(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 2)

	preDelete := seedDatedBackups(t, svc, "pre_delete_old", "pre_delete", DefaultBackupRetention)
	regular := seedDatedBackups(t, svc, "manual_recent", "manual", 2)

	_, err := svc.CreateAutomaticBackup("pre_delete")
	require.NoError(t, err)

	assert.False(t, fileExists(svc, preDelete[0]), "the oldest pre_delete backup must be pruned once the cap of 7 is exceeded")
	kept := 0
	for _, filename := range preDelete {
		if fileExists(svc, filename) {
			kept++
		}
	}
	assert.Equal(t, DefaultBackupRetention-1, kept, "pre_delete backups must be capped at 7 among themselves")
	for _, filename := range regular {
		assert.True(t, fileExists(svc, filename), "regular backups must not be touched by the pre_delete cap")
	}
}

func TestRetention_PreRestoreKept(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 1)

	preRestore := seedDatedBackups(t, svc, "pre_restore_old", "pre_restore", 3)
	seedBackup(t, svc, "backup_manual_old.zip", "manual", time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))

	createManualBackupForTest(t, svc)

	for _, filename := range preRestore {
		assert.True(t, fileExists(svc, filename), "pre_restore backups must never be pruned")
	}
	assert.False(t, fileExists(svc, "backup_manual_old.zip"), "the older regular backup must be pruned")
}

func TestRetention_UploadingRemoteCopyKept(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 1)

	uploading := seedBackup(t, svc, "backup_uploading_old.zip", "manual", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	seedBackup(t, svc, "backup_plain_old.zip", "manual", time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC))
	target := models.RemoteStorageTarget{UUID: uuid.NewString(), Name: "target", Type: "s3"}
	require.NoError(t, svc.db.Create(&target).Error)
	require.NoError(t, svc.db.Create(&models.BackupRemoteCopy{
		BackupRecordID: uploading.ID, RemoteTargetID: target.ID, Status: "uploading",
	}).Error)

	createManualBackupForTest(t, svc)

	assert.True(t, fileExists(svc, "backup_uploading_old.zip"), "an archive with an uploading remote copy must not be pruned")
	assert.False(t, fileExists(svc, "backup_plain_old.zip"), "the other older regular backup must be pruned")
}

func TestRetention_PruneRemovesRecordsAndRemoteCopies(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 1)

	old := seedBackup(t, svc, "backup_old_with_copy.zip", "manual", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	target := models.RemoteStorageTarget{UUID: uuid.NewString(), Name: "target", Type: "s3"}
	require.NoError(t, svc.db.Create(&target).Error)
	require.NoError(t, svc.db.Create(&models.BackupRemoteCopy{
		BackupRecordID: old.ID, RemoteTargetID: target.ID, Status: "uploaded",
	}).Error)

	createManualBackupForTest(t, svc)

	assert.False(t, fileExists(svc, "backup_old_with_copy.zip"))
	var recordCount, copyCount int64
	require.NoError(t, svc.db.Model(&models.BackupRecord{}).Where("filename = ?", "backup_old_with_copy.zip").Count(&recordCount).Error)
	require.NoError(t, svc.db.Model(&models.BackupRemoteCopy{}).Where("backup_record_id = ?", old.ID).Count(&copyCount).Error)
	assert.Zero(t, recordCount, "the pruned archive's BackupRecord must be deleted")
	assert.Zero(t, copyCount, "the pruned archive's BackupRemoteCopy rows must be deleted")
}

func TestRetention_PruneErrorDoesNotFailJob(t *testing.T) {
	svc := newRetentionTestService(t)
	svc.cleanupOld = func(int) (int, error) { return 0, fmt.Errorf("forced prune failure") }

	job, err := svc.StartCreateBackupJob(BackupOptions{Type: "manual"}, RequestAuditInfo{})
	require.NoError(t, err)
	svc.WaitForJobs()

	finished, err := svc.GetBackupJob(job.UUID)
	require.NoError(t, err)
	assert.Equal(t, "completed", finished.Status, "a prune failure must not fail the backup job")

	_, err = svc.CreateBackupWithOptions(BackupOptions{Type: "manual"})
	assert.NoError(t, err, "a prune failure must not fail a synchronous backup")
}

func TestRetention_ScheduledPathPrunesExactlyOnce(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 3)
	keeps := countingCleanup(svc)

	svc.RunScheduledBackup()

	assert.Equal(t, []int{3}, *keeps, "the scheduled path must prune exactly once with the configured count")
}

func TestRetention_ManualJobPrunesExactlyOnce(t *testing.T) {
	svc := newRetentionTestService(t)
	keeps := countingCleanup(svc)

	_, err := svc.StartCreateBackupJob(BackupOptions{Type: "manual"}, RequestAuditInfo{})
	require.NoError(t, err)
	svc.WaitForJobs()

	assert.Equal(t, []int{DefaultBackupRetention}, *keeps, "the manual job must prune exactly once")
}

func TestRetention_PreDeleteAutomaticBackupPrunesExactlyOnce(t *testing.T) {
	svc := newRetentionTestService(t)
	keeps := countingCleanup(svc)

	_, err := svc.CreateAutomaticBackup("pre_delete")
	require.NoError(t, err)

	assert.Equal(t, []int{DefaultBackupRetention}, *keeps, "a pre_delete backup must prune exactly once")
}

func TestRetention_RestoreSafetyBackupDoesNotPrune(t *testing.T) {
	svc := newRetentionTestService(t)
	keeps := countingCleanup(svc)

	require.True(t, svc.mu.TryLock())
	_, err := svc.createBackupLocked(BackupOptions{Type: "pre_restore"})
	svc.mu.Unlock()
	require.NoError(t, err)

	assert.Empty(t, *keeps, "the pre_restore safety backup taken by a restore must never trigger retention")
}

func TestRetention_NilCleanupSeamFallsBackToCleanupOldBackups(t *testing.T) {
	svc := newRetentionTestService(t)
	setRetentionCount(t, svc, 1)
	svc.cleanupOld = nil

	seedBackup(t, svc, "backup_fallback_old.zip", "manual", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	createManualBackupForTest(t, svc)

	assert.False(t, fileExists(svc, "backup_fallback_old.zip"), "without the seam, retention must still run through CleanupOldBackups")
}

func TestRetention_CountDefaultsAndMinimum(t *testing.T) {
	tests := []struct {
		name  string
		value *string
		want  int
	}{
		{name: "unset uses default", value: nil, want: DefaultBackupRetention},
		{name: "configured value is honoured", value: strPtr("4"), want: 4},
		{name: "zero clamps to one", value: strPtr("0"), want: 1},
		{name: "negative clamps to one", value: strPtr("-3"), want: 1},
		{name: "unparseable uses default", value: strPtr("many"), want: DefaultBackupRetention},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := newRetentionTestService(t)
			if tc.value != nil {
				require.NoError(t, upsertBackupSetting(svc.db, SettingKeyBackupRetentionCount, *tc.value, "int"))
			}
			assert.Equal(t, tc.want, svc.retentionCount())
		})
	}
}

func TestRetention_RetentionCountWithoutDatabase(t *testing.T) {
	svc := &BackupService{}
	assert.Equal(t, DefaultBackupRetention, svc.retentionCount())
}

func TestRetention_BackupRecordTypesSingleQuery(t *testing.T) {
	svc := newRetentionTestService(t)
	seedBackup(t, svc, "backup_types_manual.zip", "manual", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	seedBackup(t, svc, "backup_types_restore.zip", "pre_restore", time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC))

	types, err := svc.backupRecordTypes([]string{"backup_types_manual.zip", "backup_types_restore.zip", "backup_unrecorded.zip"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"backup_types_manual.zip":  "manual",
		"backup_types_restore.zip": "pre_restore",
	}, types, "only recorded files appear in the map")

	noDB := &BackupService{}
	empty, err := noDB.backupRecordTypes([]string{"backup_types_manual.zip"})
	require.NoError(t, err)
	assert.Empty(t, empty)
}

func TestRetention_PruneFailsClosedWhenRecordLookupFails(t *testing.T) {
	svc := newRetentionTestService(t)
	seedBackup(t, svc, "backup_closed_db_old.zip", "manual", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	seedBackup(t, svc, "backup_closed_db_new.zip", "pre_restore", time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))

	sqlDB, err := svc.db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	deleted, err := svc.CleanupOldBackups(1)
	require.Error(t, err)
	assert.Zero(t, deleted)
	assert.True(t, fileExists(svc, "backup_closed_db_old.zip"), "without record types nothing may be pruned")
	assert.True(t, fileExists(svc, "backup_closed_db_new.zip"))
}
