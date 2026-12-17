package services

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// dupFailOn makes statements of op ("create", "query" or "delete") on table fail with an injected error while the
// returned arm(true) is in effect. Callers arm it only around the operation under test, so their own checks still run.
func dupFailOn(t *testing.T, db *gorm.DB, op, table string) (arm func(bool)) {
	t.Helper()
	armed := false
	fail := func(tx *gorm.DB) {
		if armed && tx.Statement.Table == table {
			_ = tx.AddError(errors.New("injected " + op + " failure on " + table))
		}
	}
	name := "test:fail_" + op + "_" + table
	var err error
	switch op {
	case "create":
		err = db.Callback().Create().Before("gorm:create").Register(name, fail)
	case "query":
		err = db.Callback().Query().Before("gorm:query").Register(name, fail)
	case "delete":
		err = db.Callback().Delete().Before("gorm:delete").Register(name, fail)
	default:
		t.Fatalf("unknown operation %q", op)
	}
	require.NoError(t, err)
	return func(on bool) { armed = on }
}

func TestDuplicateDomainLists_SkipBlankEntries(t *testing.T) {
	require.NoError(t, validateDuplicateSource("plex.example.com, ,  ,media.example.com"))

	domains, err := placeholderDomains("plex.example.com,,", 1)
	require.NoError(t, err)
	assert.Equal(t, "copy.plex.example.com", domains)
}

func TestCopyHostPermissions_PropagatesStorageFailures(t *testing.T) {
	t.Run("missing table copies nothing and is not an error", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		dup := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "other.example.com" })
		require.NoError(t, db.Migrator().DropTable(&models.UserPermittedHost{}))

		require.NoError(t, copyHostPermissions(db, src.ID, dup.ID))
	})

	t.Run("read failure is wrapped with the source id", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		dup := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "other.example.com" })
		dupFailOn(t, db, "query", "user_permitted_hosts")(true)

		err := copyHostPermissions(db, src.ID, dup.ID)
		assert.ErrorContains(t, err, "read permissions of proxy host")
	})

	t.Run("insert failure is wrapped with the target id", func(t *testing.T) {
		db := dupTestDB(t)
		src := seedDupSource(t, db, nil)
		dup := seedDupSource(t, db, func(h *models.ProxyHost) { h.DomainNames = "other.example.com" })
		users := dupSeedUsers(t, db, 1)
		require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
		dupFailOn(t, db, "create", "user_permitted_hosts")(true)

		err := copyHostPermissions(db, src.ID, dup.ID)
		assert.ErrorContains(t, err, "copy permissions to proxy host")
	})
}

func TestDeleteHostPermissions_PropagatesDeleteFailure(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	users := dupSeedUsers(t, db, 1)
	require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
	dupFailOn(t, db, "delete", "user_permitted_hosts")(true)

	err := deleteHostPermissions(db, src.ID)
	assert.ErrorContains(t, err, "delete permissions of proxy host")
}

func TestDuplicateAsSnapshot_SourceDeletedBeforeLockIsNotFound(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	duplicatePreflightHook = func() {
		require.NoError(t, db.Exec("DELETE FROM proxy_hosts WHERE id = ?", src.ID).Error)
	}
	t.Cleanup(func() { duplicatePreflightHook = nil })

	_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestDuplicateAsSnapshot_RouteClaimCheckFailureWritesNothing(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	before := dupRowCounts(t, db)

	// Only the route-claim scan reads proxy hosts into hostRouteRow; the source reads use the model.
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_route_scan", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]hostRouteRow); ok && tx.Statement.Table == "proxy_hosts" {
			_ = tx.AddError(errors.New("injected route scan failure"))
		}
	}))

	_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	assert.ErrorContains(t, err, "check route claim")
	assert.Equal(t, before, dupRowCounts(t, db))
}

// dupSeedEmojiIcon gives the source an icon row, so the copy has to read and copy it.
func dupSeedEmojiIcon(t *testing.T, db *gorm.DB, src models.ProxyHost) {
	t.Helper()
	icon := dupIconFor(src.ID, models.IconSourceEmoji)
	require.NoError(t, db.Create(&icon).Error)
}

func TestDuplicateAsSnapshot_InsertFailuresRollBackTheWholeCopy(t *testing.T) {
	cases := []struct {
		name  string
		table string
		setup func(t *testing.T, db *gorm.DB, src models.ProxyHost)
	}{
		{
			name:  "host insert",
			table: "proxy_hosts",
		},
		{
			name:  "location insert",
			table: "locations",
			setup: func(t *testing.T, db *gorm.DB, src models.ProxyHost) {
				require.NoError(t, db.Create(&models.Location{
					UUID: uuid.NewString(), ProxyHostID: src.ID, Path: "/api",
					ForwardHost: "127.0.0.1", ForwardPort: 8081,
				}).Error)
			},
		},
		{
			name:  "icon read",
			table: "proxy_host_icons",
			setup: dupSeedEmojiIcon,
		},
		{
			name:  "icon insert",
			table: "proxy_host_icons",
			setup: dupSeedEmojiIcon,
		},
		{
			name:  "permission insert",
			table: "user_permitted_hosts",
			setup: func(t *testing.T, db *gorm.DB, src models.ProxyHost) {
				users := dupSeedUsers(t, db, 1)
				require.NoError(t, db.Create(&models.UserPermittedHost{UserID: users[0].ID, ProxyHostID: src.ID}).Error)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := dupTestDB(t)
			src := seedDupSource(t, db, nil)
			if tc.setup != nil {
				tc.setup(t, db, src)
			}
			op := "create"
			if tc.name == "icon read" {
				op = "query"
			}
			arm := dupFailOn(t, db, op, tc.table)
			before := dupRowCounts(t, db)

			arm(true)
			_, err := NewProxyHostService(db).DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
			arm(false)
			assert.Error(t, err)
			assert.Equal(t, before, dupRowCounts(t, db), "a failed copy must leave no rows behind")
		})
	}
}

// RemoveCreated undoes a copy in one transaction. A permission cleanup failure aborts the removal and keeps the copy.
func TestRemoveCreated_PermissionCleanupFailureKeepsTheCopy(t *testing.T) {
	db := dupTestDB(t)
	src := seedDupSource(t, db, nil)
	svc := NewProxyHostService(db)
	snap, err := svc.DuplicateAsSnapshot(src.UUID, true, DuplicateOptions{})
	require.NoError(t, err)
	before := dupRowCounts(t, db)

	dupFailOn(t, db, "delete", "user_permitted_hosts")(true)
	err = svc.RemoveCreated(snap)
	assert.ErrorContains(t, err, "delete permissions of proxy host")
	assert.Equal(t, before, dupRowCounts(t, db), "a failed removal must leave the copy in place")
}

// A path-prefixed route with no domains has nothing to collide with, so the location check passes without reading.
func TestCheckLocationPathConflict_BlankDomainListHasNothingToCollide(t *testing.T) {
	db := dupTestDB(t)
	seedRival(t, db, "rival.example.com", "/api")

	for _, domains := range []string{"", " , ,"} {
		assert.NoError(t, checkLocationPathConflict(db, domains, "/api", nil, 0), "domains %q", domains)
	}
}
