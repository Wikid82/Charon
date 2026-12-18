package services

import (
	"github.com/styxworks/charon/backend/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBackupServiceWave5_Rehydrate_MissingSourceIsRefused(t *testing.T) {
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o700))

	activeDB := testutil.OpenFileDBAt(t, filepath.Join(tmpDir, "active.db"))
	activeSQLDB, err := activeDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = activeSQLDB.Close() })
	require.NoError(t, activeDB.Exec(`CREATE TABLE healthcheck (id INTEGER PRIMARY KEY, value TEXT)`).Error)

	svc := &BackupService{DataDir: dataDir, DatabaseName: "charon.db"}
	err = svc.rehydrateLiveDatabase(activeDB, filepath.Join(tmpDir, "missing-restore.sqlite"))
	require.ErrorContains(t, err, "restored database file missing")
}

func TestBackupServiceWave5_Rehydrate_DisableForeignKeysError(t *testing.T) {
	activeDB, dataDir, restoreDBPath := setupRehydrateDBPair(t)

	registerBackupRawErrorHook(t, activeDB, "wave5-disable-fk", func(tx *gorm.DB) bool {
		return backupSQLContains(tx, "pragma foreign_keys = off")
	})

	svc := &BackupService{DataDir: dataDir, DatabaseName: "charon.db"}
	err := svc.rehydrateLiveDatabase(activeDB, restoreDBPath)
	require.Error(t, err)
	require.Contains(t, err.Error(), "disable foreign keys")
}

func TestBackupServiceWave5_Rehydrate_ClearTableError(t *testing.T) {
	activeDB, dataDir, restoreDBPath := setupRehydrateDBPair(t)

	registerBackupRawErrorHook(t, activeDB, "wave5-clear-users", func(tx *gorm.DB) bool {
		return backupSQLContains(tx, "delete from \"users\"")
	})

	svc := &BackupService{DataDir: dataDir, DatabaseName: "charon.db"}
	err := svc.rehydrateLiveDatabase(activeDB, restoreDBPath)
	require.Error(t, err)
	require.Contains(t, err.Error(), "clear table users")
}
