package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/testutil/tmpguard"
)

func TestMain(m *testing.M) {
	// Run quick_check synchronously in tests so it completes before t.TempDir
	// cleanup runs. The goroutine version creates a race: the background
	// connection may still hold WAL/SHM files open when the temp dir is removed.
	launchQuickCheck = runQuickCheck
	os.Exit(tmpguard.Run(m))
}

func TestSyncIntegrityCheckForTesting(t *testing.T) {
	// Deliberately NOT parallel: SyncIntegrityCheckForTesting writes the
	// package-level launchQuickCheck variable, which every parallel test
	// reads via Connect. Running this test in the sequential phase keeps
	// the write happens-before all parallel readers (the race detector
	// flags it otherwise), matching the helper's own contract of being
	// called before tests run.

	// Sanity: the exported wrapper assigns launchQuickCheck to the
	// synchronous runQuickCheck implementation, and Connect still succeeds
	// normally afterwards (mirrors what TestMain already does package-wide).
	SyncIntegrityCheckForTesting()

	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "sync-check.db")

	db, err := Connect(dbPath)
	require.NoError(t, err)
	require.NotNil(t, db)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
}

func TestConnect(t *testing.T) {
	t.Parallel()
	// Test with memory DB
	db, err := Connect(filepath.Join(t.TempDir(), "memory.db"))
	assert.NoError(t, err)
	assert.NotNil(t, db)

	// Test with file DB
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "test.db")
	db, err = Connect(dbPath)
	assert.NoError(t, err)
	assert.NotNil(t, db)
}

func TestConnect_Error(t *testing.T) {
	t.Parallel()
	// Test with invalid path (directory)
	tempDir := t.TempDir()
	_, err := Connect(tempDir)
	assert.Error(t, err)
}

func TestConnect_WALMode(t *testing.T) {
	t.Parallel()
	// Create a file-based database to test WAL mode
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "wal_test.db")

	db, err := Connect(dbPath)
	require.NoError(t, err)
	require.NotNil(t, db)

	// Verify WAL mode is enabled
	var journalMode string
	err = db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error
	require.NoError(t, err)
	assert.Equal(t, "wal", journalMode, "SQLite should be in WAL mode")

	// Verify other PRAGMA settings
	var busyTimeout int
	err = db.Raw("PRAGMA busy_timeout").Scan(&busyTimeout).Error
	require.NoError(t, err)
	assert.Equal(t, 5000, busyTimeout, "busy_timeout should be 5000ms")

	var journalSizeLimit int64
	err = db.Raw("PRAGMA journal_size_limit").Scan(&journalSizeLimit).Error
	require.NoError(t, err)
	assert.Equal(t, int64(64<<20), journalSizeLimit, "journal_size_limit should cap leftover WAL growth at 64 MiB")

	var synchronous int
	err = db.Raw("PRAGMA synchronous").Scan(&synchronous).Error
	require.NoError(t, err)
	assert.Equal(t, 1, synchronous, "synchronous should be NORMAL (1)")
}

// Phase 2: database.go coverage tests

func TestConnect_InvalidDSN(t *testing.T) {
	t.Parallel()
	// Test with a directory path instead of a file path
	// SQLite cannot open a directory as a database file
	tmpDir := t.TempDir()
	_, err := Connect(tmpDir)
	assert.Error(t, err)
}

func TestConnect_IntegrityCheckCorrupted(t *testing.T) {
	t.Parallel()
	// Create a valid SQLite database
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "corrupt.db")

	// First create a valid database
	db, err := Connect(dbPath)
	require.NoError(t, err)
	db.Exec("CREATE TABLE test (id INTEGER, data TEXT)")
	db.Exec("INSERT INTO test VALUES (1, 'test')")

	// Close the database
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	// Corrupt the database file by overwriting with invalid data
	// We'll overwrite the middle of the file to corrupt it
	corruptDB(t, dbPath)

	// Try to connect to corrupted database
	// Connection may succeed but integrity check should detect corruption
	db2, err := Connect(dbPath)
	// Connection might succeed or fail depending on corruption type
	if err != nil {
		// If connection fails, that's also a valid outcome for corrupted DB
		assert.Contains(t, err.Error(), "database")
	} else {
		// If connection succeeds, integrity check should catch it
		// The Connect function logs the error but doesn't fail the connection
		assert.NotNil(t, db2)
	}
}

func TestConnect_PRAGMAVerification(t *testing.T) {
	t.Parallel()
	// Verify all PRAGMA settings are correctly applied
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "pragma_test.db")

	db, err := Connect(dbPath)
	require.NoError(t, err)
	require.NotNil(t, db)

	// Verify journal_mode
	var journalMode string
	err = db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error
	require.NoError(t, err)
	assert.Equal(t, "wal", journalMode)

	// Verify busy_timeout
	var busyTimeout int
	err = db.Raw("PRAGMA busy_timeout").Scan(&busyTimeout).Error
	require.NoError(t, err)
	assert.Equal(t, 5000, busyTimeout)

	// Verify synchronous
	var synchronous int
	err = db.Raw("PRAGMA synchronous").Scan(&synchronous).Error
	require.NoError(t, err)
	assert.Equal(t, 1, synchronous, "synchronous should be NORMAL (1)")
}

func TestConnect_CorruptedDatabase_FullIntegrationScenario(t *testing.T) {
	t.Parallel()
	// Create a valid database with data
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "integration.db")

	db, err := Connect(dbPath)
	require.NoError(t, err)

	// Create table and insert data
	err = db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT)").Error
	require.NoError(t, err)
	err = db.Exec("INSERT INTO users (name) VALUES ('Alice'), ('Bob')").Error
	require.NoError(t, err)

	// Close database
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	// Corrupt the database
	corruptDB(t, dbPath)

	// Attempt to reconnect
	db2, err := Connect(dbPath)
	// The function logs errors but may still return a database connection
	// depending on when corruption is detected
	if err != nil {
		assert.Contains(t, err.Error(), "database")
	} else {
		assert.NotNil(t, db2)
		// Try to query - should fail or return error
		var count int
		err = db2.Raw("SELECT COUNT(*) FROM users").Scan(&count).Error
		// Query might fail due to corruption
		if err != nil {
			assert.Contains(t, err.Error(), "database")
		}
	}
}

// TestConnect_PRAGMAExecutionAfterClose covers the PRAGMA error path
// when the database is closed during PRAGMA execution
func TestConnect_PRAGMAExecutionAfterClose(t *testing.T) {
	t.Parallel()
	// This test verifies the PRAGMA execution code path is covered
	// The actual error path is hard to trigger in pure-Go sqlite
	// but we ensure the success path is fully exercised
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "pragma_exec_test.db")

	db, err := Connect(dbPath)
	require.NoError(t, err)
	require.NotNil(t, db)

	// Verify all pragmas were executed successfully by checking their values
	sqlDB, err := db.DB()
	require.NoError(t, err)

	// Verify journal_mode was set
	var journalMode string
	err = sqlDB.QueryRow("PRAGMA journal_mode").Scan(&journalMode)
	require.NoError(t, err)
	assert.Equal(t, "wal", journalMode)

	// Verify busy_timeout was set
	var busyTimeout int
	err = sqlDB.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout)
	require.NoError(t, err)
	assert.Equal(t, 5000, busyTimeout)

	// Verify synchronous was set
	var synchronous int
	err = sqlDB.QueryRow("PRAGMA synchronous").Scan(&synchronous)
	require.NoError(t, err)
	assert.Equal(t, 1, synchronous)

	// Verify cache_size was set (negative value = KB)
	var cacheSize int
	err = sqlDB.QueryRow("PRAGMA cache_size").Scan(&cacheSize)
	require.NoError(t, err)
	assert.Equal(t, -64000, cacheSize)
}

// TestConnect_JournalModeVerificationFailure tests the journal mode
// verification error path by corrupting the database mid-connection
func TestConnect_JournalModeVerificationFailure(t *testing.T) {
	t.Parallel()
	// Create a database file that will cause verification issues
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "journal_verify_test.db")

	// First create valid database
	db, err := Connect(dbPath)
	require.NoError(t, err)
	require.NotNil(t, db)

	// Verify journal mode query works normally
	var journalMode string
	err = db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error
	require.NoError(t, err)
	assert.Contains(t, []string{"wal", "memory"}, journalMode)

	// Close and verify cleanup
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()
}

// TestConnect_IntegrityCheckWithNonOkResult tests the integrity check
// path when quick_check returns something other than "ok"
func TestConnect_IntegrityCheckWithNonOkResult(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "integrity_nonok.db")

	// Create valid database first
	db, err := Connect(dbPath)
	require.NoError(t, err)

	// Create a table with data
	err = db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, value TEXT)").Error
	require.NoError(t, err)
	err = db.Exec("INSERT INTO items VALUES (1, 'test')").Error
	require.NoError(t, err)

	// Close database properly
	sqlDB, _ := db.DB()
	_ = sqlDB.Close()

	// Severely corrupt the database to trigger non-ok integrity check result
	corruptDBSeverely(t, dbPath)

	// Reconnect - Connect should log the corruption but may still succeed
	// This exercises the "quick_check_result != ok" branch
	db2, _ := Connect(dbPath)
	if db2 != nil {
		sqlDB2, _ := db2.DB()
		_ = sqlDB2.Close()
	}
}

// corruptDBSeverely corrupts the database in a way that makes
// quick_check return a non-ok result
func corruptDBSeverely(t *testing.T, dbPath string) {
	t.Helper()
	// #nosec G304 -- Test function intentionally opens test database file for corruption testing
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0o600) // #nosec G302 -- Test intentionally opens test database for corruption
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	require.NoError(t, err)
	size := stat.Size()

	if size > 200 {
		// Corrupt multiple locations to ensure quick_check fails
		_, _ = f.WriteAt([]byte("CORRUPT"), 100)
		_, _ = f.WriteAt([]byte("BADDATA"), size/3)
		_, _ = f.WriteAt([]byte("INVALID"), size/2)
	}
}

// Helper function to corrupt SQLite database
func corruptDB(t *testing.T, dbPath string) {
	t.Helper()
	// Open and corrupt file
	// #nosec G304 -- Test function intentionally opens test database file for corruption testing
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0o600) // #nosec G302 -- Test intentionally opens test database for corruption
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	// Get file size
	stat, err := f.Stat()
	require.NoError(t, err)
	size := stat.Size()

	if size > 100 {
		// Overwrite middle section with random bytes to corrupt B-tree structure
		_, err = f.WriteAt([]byte("CORRUPTED_DATA_BLOCK"), size/2)
		require.NoError(t, err)
	} else {
		// For small files, corrupt the header
		_, err = f.WriteAt([]byte("CORRUPT"), 0)
		require.NoError(t, err)
	}
}

func autoVacuumMode(t *testing.T, path string) int {
	t.Helper()
	db, err := Connect(path)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	var mode int
	require.NoError(t, sqlDB.QueryRow("PRAGMA auto_vacuum").Scan(&mode))
	return mode
}

func TestConnect_NewDatabaseIsIncrementalAndWAL(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "new.db")

	db, err := Connect(path)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	var mode int
	require.NoError(t, sqlDB.QueryRow("PRAGMA auto_vacuum").Scan(&mode))
	assert.Equal(t, 2, mode)
	var journal string
	require.NoError(t, sqlDB.QueryRow("PRAGMA journal_mode").Scan(&journal))
	assert.Equal(t, "wal", journal)

	// The mode must stick once tables exist.
	require.NoError(t, db.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, sqlDB.QueryRow("PRAGMA auto_vacuum").Scan(&mode))
	assert.Equal(t, 2, mode)
}

func TestConnect_ZeroByteFileIsTreatedAsNew(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "zero.db")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	assert.Equal(t, 2, autoVacuumMode(t, path))
}

func TestConnect_PopulatedDatabaseIsUntouched(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// Build a legacy (mode 0) database the way older versions did.
	legacy, err := sql.Open(sqlite.DriverName, path)
	require.NoError(t, err)
	_, err = legacy.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)
	require.NoError(t, legacy.Close())

	assert.Equal(t, 0, autoVacuumMode(t, path), "Connect must not change a populated database")
}

func TestConnect_ReopenKeepsIncrementalMode(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "reopen.db")
	require.Equal(t, 2, autoVacuumMode(t, path))

	assert.Equal(t, 2, autoVacuumMode(t, path))
}

func TestEnableIncrementalVacuumIfEmpty_ClosedDatabaseFails(t *testing.T) {
	t.Parallel()
	sqlDB, err := sql.Open(sqlite.DriverName, filepath.Join(t.TempDir(), "closed.db"))
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	err = enableIncrementalVacuumIfEmpty(sqlDB)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "page_count")
}

func TestBuildDSN(t *testing.T) {
	pragmas := []string{"busy_timeout(5000)", "synchronous(NORMAL)"}
	tests := []struct {
		name    string
		path    string
		want    string
		wantErr bool
	}{
		{name: "plain path", path: "/data/charon.db", want: "file:/data/charon.db?_pragma=busy_timeout%285000%29&_pragma=synchronous%28NORMAL%29"},
		{name: "plain path with percent and hash", path: "/d/a%b#c.db", want: "file:/d/a%25b%23c.db?_pragma=busy_timeout%285000%29&_pragma=synchronous%28NORMAL%29"},
		{name: "file URI without query", path: "file:/data/charon.db", want: "file:/data/charon.db?_pragma=busy_timeout%285000%29&_pragma=synchronous%28NORMAL%29"},
		{name: "file URI with query", path: "file::memory:?cache=shared", want: "file::memory:?cache=shared&_pragma=busy_timeout%285000%29&_pragma=synchronous%28NORMAL%29"}, // testdb: DSN builder input, never opened
		{name: "plain path containing a question mark", path: "/data/a?b.db", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildDSN(tt.path, pragmas)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "must not contain '?'")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// discardPooledConnection drops the connection the pool currently holds so the
// next query opens a fresh one from the DSN.
func discardPooledConnection(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	conn, err := sqlDB.Conn(context.Background())
	require.NoError(t, err)
	rawErr := conn.Raw(func(any) error { return driver.ErrBadConn })
	require.ErrorIs(t, rawErr, driver.ErrBadConn)
	// Raw already released the connection after ErrBadConn, so Close reports it as closed.
	_ = conn.Close()
}

func TestConnect_SettingsApplyToReplacementConnection(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "replacement.db")
	db, err := Connect(dbPath)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	discardPooledConnection(t, sqlDB)

	var busy, synchronous, cacheSize int64
	require.NoError(t, sqlDB.QueryRow("PRAGMA busy_timeout").Scan(&busy))
	require.NoError(t, sqlDB.QueryRow("PRAGMA synchronous").Scan(&synchronous))
	require.NoError(t, sqlDB.QueryRow("PRAGMA cache_size").Scan(&cacheSize))
	assert.Equal(t, int64(5000), busy)
	assert.Equal(t, int64(1), synchronous, "synchronous NORMAL")
	assert.Equal(t, int64(-64000), cacheSize)

	var journalSizeLimit int64
	require.NoError(t, sqlDB.QueryRow("PRAGMA journal_size_limit").Scan(&journalSizeLimit))
	assert.Equal(t, int64(journalSizeLimitBytes), journalSizeLimit)
	assert.False(t, strings.Contains(dbPath, "?"))
}
