package testutil

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// busyTimeoutMS matches the busy_timeout that database.Connect applies.
const busyTimeoutMS = 5000

var (
	dsnCounter   atomic.Uint64
	dsnUnsafeRun = regexp.MustCompile(`[^A-Za-z0-9_]+`)
	// pathURIEscaper escapes the characters SQLite would read as URI syntax inside a plain file path.
	pathURIEscaper = strings.NewReplacer("%", "%25", "#", "%23")
)

// DBOption adjusts a test database opened by OpenMemoryDB or OpenFileDB.
type DBOption func(*dbOptions)

type dbOptions struct {
	models         []any
	foreignKeys    bool
	productionPool bool
	gormConfig     *gorm.Config
}

// WithModels runs AutoMigrate for the given models after the open; the test fails on a migrate error.
func WithModels(models ...any) DBOption {
	return func(o *dbOptions) { o.models = append(o.models, models...) }
}

// WithoutForeignKeys opens with reference enforcement off, for tests that model rows without their parent.
func WithoutForeignKeys() DBOption {
	return func(o *dbOptions) { o.foreignKeys = false }
}

// WithProductionPool caps the pool at one connection, as database.Connect does.
func WithProductionPool() DBOption {
	return func(o *dbOptions) { o.productionPool = true }
}

// WithGormConfig replaces the default gorm.Config (silent logger).
func WithGormConfig(cfg *gorm.Config) DBOption {
	return func(o *dbOptions) { o.gormConfig = cfg }
}

func newDBOptions(opts []DBOption) dbOptions {
	o := dbOptions{foreignKeys: true}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// OpenMemoryDB opens a new in-memory SQLite database that no other call in this process can reach, on the
// production driver with the production per-connection pragmas. The pool is closed at test cleanup.
func OpenMemoryDB(t testing.TB, opts ...DBOption) *gorm.DB {
	t.Helper()
	o := newDBOptions(opts)
	return openDB(t, memoryDSN(t, o), o, false)
}

// OpenFileDB opens a database file under t.TempDir() with the production pragmas and WAL journal, and returns
// the handle and the file path. For tests that reopen the file, back it up, or hand the path to code under test.
func OpenFileDB(t testing.TB, opts ...DBOption) (db *gorm.DB, path string) {
	t.Helper()
	o := newDBOptions(opts)
	path = filepath.Join(t.TempDir(), uniqueDBName(t)+".db")
	dsn := "file:" + pathURIEscaper.Replace(path) + "?" + pragmaParams(connectionPragmas(o.foreignKeys))
	db = openDB(t, dsn, o, true)
	return db, path
}

// OpenFileDBAt opens a second handle on an existing database file, with the same production pragmas as OpenFileDB.
// It does not see faults injected on the first handle, so a test can read what those faults left behind.
func OpenFileDBAt(t testing.TB, path string, opts ...DBOption) *gorm.DB {
	t.Helper()
	o := newDBOptions(opts)
	dsn := "file:" + pathURIEscaper.Replace(path) + "?" + pragmaParams(connectionPragmas(o.foreignKeys))
	return openDB(t, dsn, o, false)
}

// OpenFileDBReadOnly opens an existing database file read-only, with the production pragmas. Writes through the
// returned handle fail, which lets a test check what a read-only consumer sees.
func OpenFileDBReadOnly(t testing.TB, path string, opts ...DBOption) *gorm.DB {
	t.Helper()
	o := newDBOptions(opts)
	dsn := "file:" + pathURIEscaper.Replace(path) + "?mode=ro&" + pragmaParams(connectionPragmas(o.foreignKeys))
	return openDB(t, dsn, o, false)
}

// MemoryDSN returns the production-driver DSN that OpenMemoryDB would use, for code under test that opens its
// own connection from a DSN string. Each call returns a new name. The database exists only while at least one
// connection to it is open.
func MemoryDSN(t testing.TB) string {
	t.Helper()
	return memoryDSN(t, newDBOptions(nil))
}

// ConnectionPragmas returns the per-connection pragmas the helpers apply, in _pragma form.
func ConnectionPragmas() []string {
	return connectionPragmas(true)
}

// LegacyMemoryDSN returns a cgo-driver DSN for packages not yet migrated; removed when the migration ends.
// It is the pre-helper builder, unchanged: the name is the sanitized test name plus a process-wide counter,
// with the given query parameters appended.
func LegacyMemoryDSN(t testing.TB, params ...string) string {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", uniqueDBName(t))
	for _, p := range params {
		dsn += "&" + p
	}
	return dsn
}

// uniqueDBName combines the sanitized test name with a process-wide counter, so it stays unique across -count,
// shuffling, parallel tests and subtests.
func uniqueDBName(t testing.TB) string {
	name := dsnUnsafeRun.ReplaceAllString(strings.ReplaceAll(t.Name(), "/", "_"), "_")
	return fmt.Sprintf("%s_%d", name, dsnCounter.Add(1))
}

// memoryDSN uses the memdb VFS: each name is a private in-memory database with normal file locking, so
// busy_timeout makes concurrent writers wait instead of failing on a shared-cache table lock.
func memoryDSN(t testing.TB, o dbOptions) string {
	t.Helper()
	return "file:/" + uniqueDBName(t) + "?vfs=memdb&" + pragmaParams(connectionPragmas(o.foreignKeys))
}

// connectionPragmas mirrors database.connectionPragmas; the parity test in internal/database keeps them equal.
func connectionPragmas(foreignKeys bool) []string {
	fk := "foreign_keys(0)"
	if foreignKeys {
		fk = "foreign_keys(1)"
	}
	return []string{
		fk,
		fmt.Sprintf("busy_timeout(%d)", busyTimeoutMS),
		"synchronous(NORMAL)",
		"cache_size(-64000)",
		"journal_size_limit(67108864)",
	}
}

// pragmaParams encodes the pragmas as glebarez _pragma query parameters.
func pragmaParams(pragmas []string) string {
	params := make([]string, 0, len(pragmas))
	for _, p := range pragmas {
		params = append(params, "_pragma="+url.QueryEscape(p))
	}
	return strings.Join(params, "&")
}

// openDB opens dsn with the production driver, applies the pool settings, checks the pragmas that the driver
// applied to the connection, and runs the requested migrations. The pool is closed at test cleanup.
func openDB(t testing.TB, dsn string, o dbOptions, walFile bool) *gorm.DB {
	t.Helper()
	cfg := o.gormConfig
	if cfg == nil {
		cfg = &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	}
	db, err := gorm.Open(sqlite.Open(dsn), cfg)
	if err != nil {
		t.Fatalf("failed to open test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("failed to get sql handle: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	// A memdb database lives only while a connection is open, so the pool never closes its idle connections.
	sqlDB.SetConnMaxIdleTime(0)
	sqlDB.SetConnMaxLifetime(0)
	if o.productionPool {
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	} else {
		sqlDB.SetMaxIdleConns(2)
	}

	if err := checkPragmas(db, o.foreignKeys); err != nil {
		t.Fatalf("test database connection: %v", err)
	}
	if walFile {
		if err := db.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
			t.Fatalf("failed to enable WAL journal: %v", err)
		}
	}
	if len(o.models) > 0 {
		if err := db.AutoMigrate(o.models...); err != nil {
			t.Fatalf("failed to migrate test database: %v", err)
		}
	}
	return db
}

// checkPragmas reads back the pragmas the DSN was meant to apply. The driver ignores unknown parameters
// silently, so a mismatch here is the only signal that a pragma did not reach the connection.
func checkPragmas(db *gorm.DB, foreignKeys bool) error {
	var fk, busy int
	if err := db.Raw("PRAGMA foreign_keys").Scan(&fk).Error; err != nil {
		return fmt.Errorf("read PRAGMA foreign_keys: %w", err)
	}
	if err := db.Raw("PRAGMA busy_timeout").Scan(&busy).Error; err != nil {
		return fmt.Errorf("read PRAGMA busy_timeout: %w", err)
	}
	wantFK := 0
	if foreignKeys {
		wantFK = 1
	}
	if fk != wantFK {
		return fmt.Errorf("PRAGMA foreign_keys = %d, want %d: the driver did not apply the connection pragma", fk, wantFK)
	}
	if busy != busyTimeoutMS {
		return fmt.Errorf("PRAGMA busy_timeout = %d, want %d: the driver did not apply the connection pragma", busy, busyTimeoutMS)
	}
	return nil
}

// CloseDB closes every connection behind db. In WAL mode the last close folds the write-ahead log into the database
// file, so a test can hand the file to code that reads it directly.
func CloseDB(t testing.TB, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("access sql handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
}
