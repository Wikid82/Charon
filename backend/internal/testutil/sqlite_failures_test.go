package testutil

import (
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// stoppingTB records the first Fatalf message and ends the calling goroutine, the way testing.T does, so a helper
// that fails part way can be observed without failing the enclosing test.
type stoppingTB struct {
	testing.TB
	fatal string
}

func (s *stoppingTB) Fatalf(format string, args ...any) {
	s.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// runStopping calls fn with a stoppingTB in its own goroutine and returns the Fatalf message, or "" if fn returned
// without one.
func runStopping(t *testing.T, fn func(tb testing.TB)) string {
	t.Helper()
	tb := &stoppingTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(tb)
	}()
	<-done
	return tb.fatal
}

// plainFileDB creates a database file with the default rollback journal and closes it, so a later handle can open
// it with a different mode.
func plainFileDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "plain.db")
	db := OpenFileDBAt(t, path, WithModels(&probeRow{}))
	CloseDB(t, db)
	return path
}

func TestOpenDB_ReportsEachFailedStep(t *testing.T) {
	o := newDBOptions(nil)
	pragmas := pragmaParams(connectionPragmas(true))

	tests := []struct {
		name string
		open func(tb testing.TB)
		want string
	}{
		{
			name: "missing parent directory",
			open: func(tb testing.TB) {
				dsn := "file:" + pathURIEscaper.Replace(filepath.Join(t.TempDir(), "missing", "x.db")) + "?" + pragmas
				openDB(tb, dsn, o, false)
			},
			want: "failed to open test database",
		},
		{
			name: "pragmas not applied",
			open: func(tb testing.TB) {
				openDB(tb, "file:/"+uniqueDBName(t)+"?vfs=memdb", o, false)
			},
			want: "test database connection: PRAGMA foreign_keys = 0, want 1",
		},
		{
			name: "journal cannot change on a read-only file",
			open: func(tb testing.TB) {
				dsn := "file:" + pathURIEscaper.Replace(plainFileDB(t)) + "?mode=ro&" + pragmas
				openDB(tb, dsn, o, true)
			},
			want: "failed to enable WAL journal",
		},
		{
			name: "model cannot be migrated on a read-only file",
			open: func(tb testing.TB) {
				dsn := "file:" + pathURIEscaper.Replace(plainFileDB(t)) + "?mode=ro&" + pragmas
				openDB(tb, dsn, newDBOptions([]DBOption{WithModels(&gateProbeRow{})}), false)
			},
			want: "failed to migrate test database",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Contains(t, runStopping(t, tc.open), tc.want)
		})
	}
}

func TestCheckPragmas_ReportsReadFailure(t *testing.T) {
	db := OpenMemoryDB(t)
	require.NoError(t, sqlHandle(t, db).Close())
	require.ErrorContains(t, checkPragmas(db, true), "read PRAGMA foreign_keys")
}

func TestCloseDB_ClosesThePool(t *testing.T) {
	db, _ := OpenFileDB(t)
	CloseDB(t, db)
	require.Error(t, sqlHandle(t, db).Ping(), "the pool must be closed")
}

func TestCloseDB_ReportsMissingHandle(t *testing.T) {
	fatal := runStopping(t, func(tb testing.TB) {
		CloseDB(tb, &gorm.DB{Config: &gorm.Config{}})
	})
	require.Contains(t, fatal, "access sql handle")
}
