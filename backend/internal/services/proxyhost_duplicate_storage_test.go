package services

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// TestDuplicateWriteFailuresAreStorageErrors refuses each insert of a copy in turn. Every failure is a storage error,
// so the handler answers 500, and the copy leaves no row behind.
func TestDuplicateWriteFailuresAreStorageErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		table string
	}{
		{name: "host insert", table: "proxy_hosts"},
		{name: "location insert", table: "locations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := setupProxyHostTestDB(t)
			service := NewProxyHostService(db)
			hostUUID := "dup-fail-" + tc.table
			seedLocationRows(t, service, hostUUID, models.Location{UUID: "dup-fail-loc", Path: "/one", ForwardHost: "10.0.0.31", ForwardPort: 8080})
			refuseOn(t, db, "INSERT", tc.table)

			_, err := service.DuplicateAsSnapshot(hostUUID, true, DuplicateOptions{})
			require.ErrorIs(t, err, ErrHostStorage)
			assertNoCopyRows(t, db, 1)
		})
	}
}

// TestDuplicateReadFailureIsStorageError covers a failed read of the stored host row: the source read outside the lock
// is a storage error as well.
func TestDuplicateReadFailureIsStorageError(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	seedLocationRows(t, service, "dup-read-fail", models.Location{UUID: "dup-read-loc", Path: "/one", ForwardHost: "10.0.0.32", ForwardPort: 8080})
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_duplicate_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "proxy_hosts" {
			_ = tx.AddError(errors.New("simulated duplicate read failure"))
		}
	}))

	_, err := service.DuplicateAsSnapshot("dup-read-fail", true, DuplicateOptions{})
	require.ErrorIs(t, err, ErrHostStorage)
	assert.NotErrorIs(t, err, gorm.ErrRecordNotFound)
}

// TestDuplicateOfMissingSourceIsNotFoundNotStorage keeps gorm.ErrRecordNotFound unwrapped from storage, so a missing
// source still answers 404.
func TestDuplicateOfMissingSourceIsNotFoundNotStorage(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	_, err := service.DuplicateAsSnapshot("no-such-host", true, DuplicateOptions{})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.NotErrorIs(t, err, ErrHostStorage)
}

// assertNoCopyRows checks that only want proxy host rows remain after a refused copy.
func assertNoCopyRows(t *testing.T, db *gorm.DB, want int64) {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&models.ProxyHost{}).Count(&n).Error)
	assert.Equal(t, want, n, "a refused copy writes no host row")
}
