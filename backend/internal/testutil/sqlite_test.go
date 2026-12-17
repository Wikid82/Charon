package testutil

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// probeRow is a minimal model for the migration and file-database tests.
type probeRow struct {
	ID uint `gorm:"primaryKey"`
}

// sqlHandle returns the *sql.DB behind db so tests can inspect the pool.
func sqlHandle(t *testing.T, db *gorm.DB) *sql.DB {
	t.Helper()
	sqlDB, err := db.DB()
	require.NoError(t, err)
	return sqlDB
}

func TestLegacyMemoryDSN_UniqueWithinTest(t *testing.T) {
	a, b := LegacyMemoryDSN(t), LegacyMemoryDSN(t)
	require.NotEqual(t, a, b)
	require.True(t, strings.HasPrefix(a, "file:TestLegacyMemoryDSN_UniqueWithinTest_"))
	require.Contains(t, a, "?mode=memory&cache=shared")
}

func TestLegacyMemoryDSN_Subtests(t *testing.T) {
	seen := map[string]bool{LegacyMemoryDSN(t): true}
	for _, name := range []string{"a/b", "a b", "same", "same"} {
		t.Run(name, func(t *testing.T) {
			dsn := LegacyMemoryDSN(t)
			require.False(t, seen[dsn])
			seen[dsn] = true
			// Only the characters of the sanitized name may appear before the query.
			base := strings.SplitN(strings.TrimPrefix(dsn, "file:"), "?", 2)[0]
			require.NotContains(t, base, "/")
			require.NotContains(t, base, " ")
		})
	}
}

func TestLegacyMemoryDSN_AppendsParams(t *testing.T) {
	dsn := LegacyMemoryDSN(t, "_journal_mode=WAL", "_busy_timeout=5000")
	require.True(t, strings.HasSuffix(dsn, "&_journal_mode=WAL&_busy_timeout=5000"))
}

func TestLegacyMemoryDSN_AcceptsTB(t *testing.T) {
	var tb testing.TB = t
	require.Contains(t, LegacyMemoryDSN(tb), "cache=shared")
	res := testing.Benchmark(func(b *testing.B) {
		require.Contains(b, LegacyMemoryDSN(b, "_journal_mode=WAL"), "&_journal_mode=WAL")
	})
	require.NotNil(t, res)
}

func TestMemoryDSN_UniqueWithinTest(t *testing.T) {
	a, b := MemoryDSN(t), MemoryDSN(t)
	require.NotEqual(t, a, b)
	require.True(t, strings.HasPrefix(a, "file:/TestMemoryDSN_UniqueWithinTest_"))
	require.Contains(t, a, "?vfs=memdb&_pragma=")
}

func TestMemoryDSN_CarriesProductionPragmas(t *testing.T) {
	dsn := MemoryDSN(t)
	for _, pragma := range ConnectionPragmas() {
		require.Contains(t, dsn, "_pragma="+url.QueryEscape(pragma))
	}
	require.Contains(t, ConnectionPragmas(), "foreign_keys(1)")
}

func TestMemoryDSN_AcceptsTB(t *testing.T) {
	var tb testing.TB = t
	require.Contains(t, MemoryDSN(tb), "?vfs=memdb")
}

func TestOpenMemoryDB_IsolatedAndClosedOnCleanup(t *testing.T) {
	var closedProbe func() error
	t.Run("inner", func(t *testing.T) {
		db := OpenMemoryDB(t)
		require.NoError(t, db.Exec("CREATE TABLE x (id INTEGER)").Error)
		sqlDB := sqlHandle(t, db)
		closedProbe = sqlDB.Ping
		require.NoError(t, closedProbe())

		other := OpenMemoryDB(t)
		require.Error(t, other.Exec("SELECT * FROM x").Error, "databases must not share state")
	})
	require.Error(t, closedProbe(), "pool must be closed after the test")
}

func TestOpenMemoryDB_EnforcesReferences(t *testing.T) {
	db := OpenMemoryDB(t)
	require.NoError(t, db.Exec("CREATE TABLE parents (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id))").Error)
	err := db.Exec("INSERT INTO children (id, parent_id) VALUES (1, 99)").Error
	require.Error(t, err, "a reference to a missing parent must be refused")
}

func TestOpenMemoryDB_WithoutForeignKeysAcceptsMissingParent(t *testing.T) {
	db := OpenMemoryDB(t, WithoutForeignKeys())
	require.NoError(t, db.Exec("CREATE TABLE parents (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id))").Error)
	require.NoError(t, db.Exec("INSERT INTO children (id, parent_id) VALUES (1, 99)").Error)
}

func TestOpenMemoryDB_WithModelsMigrates(t *testing.T) {
	db := OpenMemoryDB(t, WithModels(&probeRow{}))
	require.NoError(t, db.Create(&probeRow{}).Error)
}

func TestOpenMemoryDB_WithGormConfigIsUsed(t *testing.T) {
	cfg := &gorm.Config{Logger: logger.Discard}
	db := OpenMemoryDB(t, WithGormConfig(cfg))
	require.Same(t, cfg, db.Config)
}

func TestOpenMemoryDB_PoolSizeDefaultAndProduction(t *testing.T) {
	t.Run("default pool is unbounded", func(t *testing.T) {
		require.Equal(t, 0, sqlHandle(t, OpenMemoryDB(t)).Stats().MaxOpenConnections)
	})
	t.Run("production pool caps one connection", func(t *testing.T) {
		require.Equal(t, 1, sqlHandle(t, OpenMemoryDB(t, WithProductionPool())).Stats().MaxOpenConnections)
	})
}

func TestCheckPragmas_ReportsDriftedPragma(t *testing.T) {
	db := OpenMemoryDB(t, WithProductionPool())
	require.NoError(t, checkPragmas(db, true))

	t.Run("foreign keys", func(t *testing.T) {
		require.NoError(t, db.Exec("PRAGMA foreign_keys = OFF").Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("PRAGMA foreign_keys = ON").Error) })
		require.ErrorContains(t, checkPragmas(db, true), "PRAGMA foreign_keys = 0, want 1")
	})
	t.Run("busy timeout", func(t *testing.T) {
		require.NoError(t, db.Exec("PRAGMA busy_timeout = 50").Error)
		t.Cleanup(func() { require.NoError(t, db.Exec("PRAGMA busy_timeout = 5000").Error) })
		require.ErrorContains(t, checkPragmas(db, true), "PRAGMA busy_timeout = 50, want 5000")
	})
}

// warmConnections opens n pooled connections and returns them to the pool. A connection opened while another
// connection holds the write lock waits out busy_timeout before it can read the schema, so the probes open
// their connections before taking the lock.
func warmConnections(t *testing.T, db *gorm.DB, n int) {
	t.Helper()
	ctx := context.Background()
	conns := make([]*sql.Conn, 0, n)
	for range n {
		conn, err := sqlHandle(t, db).Conn(ctx)
		require.NoError(t, err)
		conns = append(conns, conn)
	}
	for _, conn := range conns {
		require.NoError(t, conn.Close())
	}
}

// TestOpenMemoryDB_ConcurrentWritersWaitForTheLock is the D1 proof: in-memory databases use the memdb VFS, so a
// second connection waits for the write lock under busy_timeout instead of failing on a shared-cache table lock.
func TestOpenMemoryDB_ConcurrentWritersWaitForTheLock(t *testing.T) {
	t.Run("writer proceeds once the holder commits", func(t *testing.T) {
		db := OpenMemoryDB(t)
		require.NoError(t, db.Exec("CREATE TABLE lock_probe (id INTEGER PRIMARY KEY)").Error)
		warmConnections(t, db, 2)

		holder := db.Begin()
		require.NoError(t, holder.Error)
		require.NoError(t, holder.Exec("INSERT INTO lock_probe (id) VALUES (1)").Error)

		written := make(chan error, 1)
		go func() { written <- db.Exec("INSERT INTO lock_probe (id) VALUES (2)").Error }()
		time.Sleep(100 * time.Millisecond)
		require.NoError(t, holder.Commit().Error)

		select {
		case err := <-written:
			require.NoError(t, err, "a writer must wait for the lock within busy_timeout")
		case <-time.After(10 * time.Second):
			t.Fatal("writer never proceeded after the holder committed")
		}
	})

	t.Run("short busy timeout fails while the lock is held", func(t *testing.T) {
		db := OpenMemoryDB(t)
		require.NoError(t, db.Exec("CREATE TABLE lock_probe (id INTEGER PRIMARY KEY)").Error)
		warmConnections(t, db, 2)

		holder := db.Begin()
		require.NoError(t, holder.Error)
		defer func() { require.NoError(t, holder.Rollback().Error) }()
		require.NoError(t, holder.Exec("INSERT INTO lock_probe (id) VALUES (1)").Error)

		ctx := context.Background()
		conn, err := sqlHandle(t, db).Conn(ctx)
		require.NoError(t, err)
		defer func() { require.NoError(t, conn.Close()) }()
		_, err = conn.ExecContext(ctx, "PRAGMA busy_timeout = 50")
		require.NoError(t, err)

		_, err = conn.ExecContext(ctx, "INSERT INTO lock_probe (id) VALUES (2)")
		require.Error(t, err, "the write must not succeed while another connection holds the lock")
		require.Contains(t, strings.ToLower(err.Error()), "locked")
	})
}

func TestOpenFileDB_WALUnderTempDir(t *testing.T) {
	db, path := OpenFileDB(t, WithModels(&probeRow{}))
	require.NoError(t, db.Create(&probeRow{}).Error)
	require.FileExists(t, path)

	var mode string
	require.NoError(t, db.Raw("PRAGMA journal_mode").Scan(&mode).Error)
	require.Equal(t, "wal", mode)
}

func TestOpenFileDBAt_SeesRowsOfFirstHandle(t *testing.T) {
	db, path := OpenFileDB(t, WithModels(&probeRow{}))
	require.NoError(t, db.Create(&probeRow{}).Error)

	reader := OpenFileDBAt(t, path)
	var count int64
	require.NoError(t, reader.Model(&probeRow{}).Count(&count).Error)
	require.Equal(t, int64(1), count)

	var fk int
	require.NoError(t, reader.Raw("PRAGMA foreign_keys").Scan(&fk).Error)
	require.Equal(t, 1, fk, "a reopened handle keeps the production pragmas")
}

// TestOpenMemoryDB_Unique checks that a table created through one handle is invisible to another.
func TestOpenMemoryDB_Unique(t *testing.T) {
	db1 := OpenMemoryDB(t)
	db2 := OpenMemoryDB(t)

	require.NoError(t, db1.Exec("CREATE TABLE test_unique (id INTEGER PRIMARY KEY)").Error)
	require.NoError(t, db1.Exec("INSERT INTO test_unique (id) VALUES (1)").Error)

	var count int64
	require.NoError(t, db2.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='test_unique'").Scan(&count).Error)
	require.Equal(t, int64(0), count, "db2 must not see the table created in db1")
}

// TestOpenMemoryDB_ParallelSafety checks that parallel subtests each get a database of their own.
func TestOpenMemoryDB_ParallelSafety(t *testing.T) {
	t.Parallel()
	for i := range 5 {
		t.Run(fmt.Sprintf("parallel-%d", i), func(t *testing.T) {
			t.Parallel()
			db := OpenMemoryDB(t)
			require.NoError(t, db.Exec(fmt.Sprintf("CREATE TABLE test_parallel_%d (id INTEGER PRIMARY KEY)", i)).Error)
		})
	}
}

// TestOpenMemoryDB_WithModelsCanInsert checks that a migrated model can be written and read back.
func TestOpenMemoryDB_WithModelsCanInsert(t *testing.T) {
	db := OpenMemoryDB(t, WithModels(&probeRow{}))
	row := &probeRow{}
	require.NoError(t, db.Create(row).Error)
	require.NotZero(t, row.ID)

	var fetched probeRow
	require.NoError(t, db.First(&fetched, row.ID).Error)
	require.Equal(t, row.ID, fetched.ID)
}

func TestOpenFileDBReadOnly_RejectsWrites(t *testing.T) {
	db, path := OpenFileDB(t, WithModels(&probeRow{}))
	require.NoError(t, db.Create(&probeRow{}).Error)

	readOnly := OpenFileDBReadOnly(t, path)
	var count int64
	require.NoError(t, readOnly.Model(&probeRow{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	require.Error(t, readOnly.Create(&probeRow{}).Error, "a read-only handle must refuse writes")
}
