package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
)

// openColumnsTestDB opens the SQLite file at path and runs stmts. The handle
// stays open until the test ends; use writeColumnsTestDB for a file that must
// be closed (flushed) before a restore reads it.
func openColumnsTestDB(t *testing.T, path string, stmts ...string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, stmt := range stmts {
		require.NoError(t, db.Exec(stmt).Error, stmt)
	}
	return db
}

// writeColumnsTestDB writes a SQLite file at path holding stmts and closes it.
func writeColumnsTestDB(t *testing.T, path string, stmts ...string) string {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	for _, stmt := range stmts {
		require.NoError(t, db.Exec(stmt).Error, stmt)
	}
	require.NoError(t, sqlDB.Close())
	return path
}

// columnsRow is one row of the test table t, scanned by column name.
type columnsRow struct {
	ID int
	A  string
	B  string
	C  string
}

func columnsTestRows(t *testing.T, db *gorm.DB) []columnsRow {
	t.Helper()
	var rows []columnsRow
	require.NoError(t, db.Raw("SELECT id, a, b, c FROM t ORDER BY id").Scan(&rows).Error)
	return rows
}

// rehydrateColumnsTest runs the live copy of backupPath into live and returns
// its error so each test can assert on the outcome.
func rehydrateColumnsTest(t *testing.T, live *gorm.DB, backupPath string) error {
	t.Helper()
	svc := &BackupService{DataDir: filepath.Dir(backupPath), DatabaseName: "charon.db"}
	return svc.rehydrateLiveDatabase(live, backupPath)
}

func TestRehydrateColumns_ColumnsMatchedByNameWhenOrderDiffers(t *testing.T) {
	dir := t.TempDir()
	live := openColumnsTestDB(t, filepath.Join(dir, "live.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, c TEXT)`,
		`INSERT INTO t (id, a, b, c) VALUES (1, 'live-a', 'live-b', 'live-c')`,
	)
	backupPath := writeColumnsTestDB(t, filepath.Join(dir, "backup.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, c TEXT, a TEXT, b TEXT)`,
		`INSERT INTO t (id, c, a, b) VALUES (7, 'c7', 'a7', 'b7')`,
	)

	require.NoError(t, rehydrateColumnsTest(t, live, backupPath))

	// The values follow their column names, not their positions in the backup.
	assert.Equal(t, []columnsRow{{ID: 7, A: "a7", B: "b7", C: "c7"}}, columnsTestRows(t, live))
}

func TestRehydrateColumns_BackupWithExtraColumnStopsLiveCopy(t *testing.T) {
	dir := t.TempDir()
	live := openColumnsTestDB(t, filepath.Join(dir, "live.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, c TEXT)`,
		`INSERT INTO t (id, a, b, c) VALUES (1, 'live-a', 'live-b', 'live-c')`,
	)
	backupPath := writeColumnsTestDB(t, filepath.Join(dir, "backup.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, c TEXT, d TEXT)`,
		`INSERT INTO t (id, a, b, c, d) VALUES (7, 'a7', 'b7', 'c7', 'd7')`,
	)

	err := rehydrateColumnsTest(t, live, backupPath)
	require.ErrorContains(t, err, "the restore finishes after a restart")
	assert.Equal(t, []columnsRow{{ID: 1, A: "live-a", B: "live-b", C: "live-c"}}, columnsTestRows(t, live),
		"the refused copy leaves the live rows as they were")
}

func TestRehydrateColumns_BackupMissingAColumnStopsLiveCopy(t *testing.T) {
	dir := t.TempDir()
	live := openColumnsTestDB(t, filepath.Join(dir, "live.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, c TEXT)`,
		`INSERT INTO t (id, a, b, c) VALUES (1, 'live-a', 'live-b', 'live-c')`,
	)
	backupPath := writeColumnsTestDB(t, filepath.Join(dir, "backup.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT)`,
		`INSERT INTO t (id, a, b) VALUES (7, 'a7', 'b7')`,
	)

	err := rehydrateColumnsTest(t, live, backupPath)
	require.ErrorContains(t, err, "the restore finishes after a restart")
	assert.Equal(t, []columnsRow{{ID: 1, A: "live-a", B: "live-b", C: "live-c"}}, columnsTestRows(t, live))
}

func TestRehydrateColumns_SameCountDifferentNamesStopsLiveCopy(t *testing.T) {
	dir := t.TempDir()
	live := openColumnsTestDB(t, filepath.Join(dir, "live.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, c TEXT)`,
		`INSERT INTO t (id, a, b, c) VALUES (1, 'live-a', 'live-b', 'live-c')`,
	)
	backupPath := writeColumnsTestDB(t, filepath.Join(dir, "backup.db"),
		`CREATE TABLE t (id INTEGER PRIMARY KEY, a TEXT, b TEXT, x TEXT)`,
		`INSERT INTO t (id, a, b, x) VALUES (7, 'a7', 'b7', 'x7')`,
	)

	err := rehydrateColumnsTest(t, live, backupPath)
	require.ErrorContains(t, err, "the restore finishes after a restart")
	assert.Equal(t, []columnsRow{{ID: 1, A: "live-a", B: "live-b", C: "live-c"}}, columnsTestRows(t, live))
}

func TestRehydrateColumns_SQLiteSequenceCopiedByName(t *testing.T) {
	dir := t.TempDir()
	live := openColumnsTestDB(t, filepath.Join(dir, "live.db"),
		`CREATE TABLE s (id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT)`,
	)
	backupPath := writeColumnsTestDB(t, filepath.Join(dir, "backup.db"),
		`CREATE TABLE s (id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT)`,
		`INSERT INTO s (v) VALUES ('one'), ('two'), ('three')`,
	)

	require.NoError(t, rehydrateColumnsTest(t, live, backupPath))

	var seq int64
	require.NoError(t, live.Raw(`SELECT seq FROM sqlite_sequence WHERE name = 's'`).Scan(&seq).Error)
	assert.Equal(t, int64(3), seq, "the restored high-water mark is copied by name")
}

func TestSameColumnSet_IgnoresOrderAndCase(t *testing.T) {
	assert.True(t, sameColumnSet([]string{"id", "A", "b"}, []string{"b", "a", "ID"}))
	assert.False(t, sameColumnSet([]string{"id", "a"}, []string{"id", "a", "b"}), "different counts differ")
	assert.False(t, sameColumnSet([]string{"id", "a"}, []string{"id", "b"}), "different names differ")
}

// TestRestoreBackupSafe_ColumnOrderDiffers_LiveCopyApplied runs the whole
// restore pipeline with a backup whose users table lists the same columns in
// another order. The live copy is applied; no restart is needed.
func TestRestoreBackupSafe_ColumnOrderDiffers_LiveCopyApplied(t *testing.T) {
	svc, live := newColumnsPipelineService(t)
	writeLimitsArchive(t, svc, "reordered.zip", []limitsTestEntry{
		{name: "charon.db", data: columnsPipelineDB(t, filepath.Join(t.TempDir(), "reordered.db"),
			`CREATE TABLE users (name TEXT, email TEXT, id INTEGER PRIMARY KEY)`,
			`INSERT INTO users (name, email, id) VALUES ('Ann', 'ann@example.com', 5)`,
		)},
	}, nil)

	result, err := svc.RestoreBackupSafe("reordered.zip", "")
	require.NoError(t, err)
	assert.True(t, result.LiveRehydrateApplied)
	assert.False(t, result.RestartRequired)

	var emails []string
	require.NoError(t, live.Raw(`SELECT email FROM users WHERE name = 'Ann'`).Scan(&emails).Error)
	assert.Equal(t, []string{"ann@example.com"}, emails)
}

// TestRestoreBackupSafe_ColumnSetDiffers_RestartPathTaken runs the whole
// pipeline with a backup whose users table lacks a column. The live copy is
// refused, the live rows are kept, and the restore waits for a restart.
func TestRestoreBackupSafe_ColumnSetDiffers_RestartPathTaken(t *testing.T) {
	svc, live := newColumnsPipelineService(t)
	writeLimitsArchive(t, svc, "missing-column.zip", []limitsTestEntry{
		{name: "charon.db", data: columnsPipelineDB(t, filepath.Join(t.TempDir(), "missing.db"),
			`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT)`,
			`INSERT INTO users (id, email) VALUES (5, 'restored@example.com')`,
		)},
	}, nil)

	result, err := svc.RestoreBackupSafe("missing-column.zip", "")
	require.NoError(t, err)
	assert.False(t, result.LiveRehydrateApplied)
	assert.True(t, result.RestartRequired)
	assert.True(t, result.DatabaseSwapPending)

	var emails []string
	require.NoError(t, live.Raw(`SELECT email FROM users`).Scan(&emails).Error)
	assert.Equal(t, []string{"live@example.com"}, emails, "the live rows are unchanged")
	assert.FileExists(t, filepath.Join(svc.DataDir, svc.DatabaseName+".pending-restore"))
}

// newColumnsPipelineService returns a service whose live database holds one
// user and one proxy host, with its db handle set so the live copy runs.
func newColumnsPipelineService(t *testing.T) (*BackupService, *gorm.DB) {
	t.Helper()
	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	livePath := filepath.Join(dataDir, "charon.db")
	live := openColumnsTestDB(t, livePath,
		`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT, name TEXT)`,
		`CREATE TABLE proxy_hosts (id INTEGER PRIMARY KEY, domain_names TEXT)`,
		`INSERT INTO users (id, email, name) VALUES (1, 'live@example.com', 'Live')`,
	)
	svc := NewBackupService(&config.Config{DatabasePath: livePath}, live, nil)
	t.Cleanup(svc.Stop)
	return svc, live
}

// columnsPipelineDB builds the database file of a test archive at path.
func columnsPipelineDB(t *testing.T, path string, stmts ...string) []byte {
	t.Helper()
	writeColumnsTestDB(t, path, append([]string{`CREATE TABLE proxy_hosts (id INTEGER PRIMARY KEY, domain_names TEXT)`}, stmts...)...)
	data, err := os.ReadFile(path) // #nosec G304 -- test-controlled path
	require.NoError(t, err)
	return data
}
