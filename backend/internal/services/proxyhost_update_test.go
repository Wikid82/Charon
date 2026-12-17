package services

import (
	"errors"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// storedHostRow reads the stored columns of the host with id, without going through the service.
func storedHostRow(t *testing.T, db *gorm.DB, id uint) models.ProxyHost {
	t.Helper()
	var host models.ProxyHost
	require.NoError(t, db.First(&host, id).Error)
	return host
}

func TestProxyHostUpdateKeepsAColumnChangedByAnotherRequest(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-concurrent", "merge-concurrent.example.com")

	// Another request renames the host between this request's read and its lock.
	run := defaultPatchRun(true)
	run.beforeLock = func() {
		require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).Update("name", "renamed elsewhere").Error)
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.ForwardPort = 9090
		return nil
	}}
	_, written, err := service.updateByID(host.ID, patch, run)
	require.NoError(t, err)

	stored := storedHostRow(t, db, host.ID)
	assert.Equal(t, "renamed elsewhere", stored.Name)
	assert.Equal(t, 9090, stored.ForwardPort)
	assert.Equal(t, 9090, written.Host.ForwardPort)
}

func TestProxyHostUpdateRetriesWhenAForwardNameChangesBeforeTheLock(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-retry", "merge-retry.example.com")

	calls := 0
	run := defaultPatchRun(true)
	run.beforeLock = func() {
		calls++
		if calls == 1 {
			require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).Update("forward_host", "10.0.0.2").Error)
		}
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.ForwardPort = 9090
		return nil
	}}
	_, written, err := service.updateByID(host.ID, patch, run)
	require.NoError(t, err)
	assert.Equal(t, 2, calls, "the second attempt must run after the forward name changed")
	assert.Equal(t, "10.0.0.2", written.Host.ForwardHost)
	assert.Equal(t, 9090, written.Host.ForwardPort)
}

func TestProxyHostUpdateReportsChangedDuringSaveAfterTheLastAttempt(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-busy", "merge-busy.example.com")

	calls := 0
	run := defaultPatchRun(true)
	run.beforeLock = func() {
		calls++
		require.NoError(t, db.Model(&models.ProxyHost{}).Where("id = ?", host.ID).
			Update("forward_host", "10.0.3."+strconv.Itoa(calls)).Error)
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return nil }}
	_, _, err := service.updateByID(host.ID, patch, run)
	assert.ErrorIs(t, err, ErrProxyHostChangedDuringSave)
	assert.Equal(t, 3, calls)
}

func TestProxyHostUpdateOfAMissingHostIsNotFound(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return nil }}

	_, _, err := service.updateByID(999, patch, defaultPatchRun(true))
	assert.ErrorIs(t, err, ErrProxyHostNotFound)

	_, _, err = service.UpdateByUUIDAsSnapshot("no-such-uuid", true, patch)
	assert.ErrorIs(t, err, ErrProxyHostNotFound)
}

func TestProxyHostUpdateOfAHostDeletedBeforeTheLockIsNotFound(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-deleted", "merge-deleted.example.com")

	run := defaultPatchRun(true)
	run.beforeLock = func() {
		require.NoError(t, db.Delete(&models.ProxyHost{}, host.ID).Error)
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return nil }}
	_, _, err := service.updateByID(host.ID, patch, run)
	assert.ErrorIs(t, err, ErrProxyHostNotFound)
}

func TestProxyHostUpdateWhenTheLockCannotBeTakenIsStorageError(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-closed", "merge-closed.example.com")

	run := defaultPatchRun(true)
	run.beforeLock = func() {
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	}
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return nil }}
	_, _, err := service.updateByID(host.ID, patch, run)
	assert.ErrorIs(t, err, ErrHostStorage)
}

func TestProxyHostUpdateStorageFailureWritesNothing(t *testing.T) {
	t.Parallel()
	db := setupAllHostTablesTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-refused", "merge-refused.example.com")

	refuseOn(t, db, "UPDATE", "proxy_hosts")
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.Name = "must not be stored"
		return nil
	}}
	_, _, err := service.updateByID(host.ID, patch, defaultPatchRun(true))
	assert.ErrorIs(t, err, ErrHostStorage)
	assert.NotEqual(t, "must not be stored", storedHostRow(t, db, host.ID).Name)
}

func TestProxyHostUpdateWhenLocationsCannotBeReadIsStorageError(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-noloc", "merge-noloc.example.com")
	require.NoError(t, db.Migrator().DropTable(&models.Location{}))

	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return nil }}
	_, _, err := service.updateByID(host.ID, patch, defaultPatchRun(true))
	assert.ErrorIs(t, err, ErrHostStorage)
}

func TestProxyHostUpdateApplyErrorIsReturnedUnchanged(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-apply", "merge-apply.example.com")

	refusal := errors.New("refused by apply")
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error { return refusal }}
	_, _, err := service.updateByID(host.ID, patch, defaultPatchRun(true))
	assert.Same(t, refusal, err)
}

func TestProxyHostUpdateGuardSeesTheStoredRowAndTheResult(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-guard", "merge-guard.example.com")
	storedName := storedHostRow(t, db, host.ID).Name

	refusal := errors.New("guard refused")
	var seenStored, seenResult string
	patch := ProxyHostPatch{
		Apply: func(h *models.ProxyHost) error {
			h.Name = "guarded"
			return nil
		},
		Guard: func(stored, result *models.ProxyHost) error {
			seenStored, seenResult = stored.Name, result.Name
			return refusal
		},
	}
	_, _, err := service.updateByID(host.ID, patch, defaultPatchRun(true))
	assert.ErrorIs(t, err, refusal)
	assert.Equal(t, storedName, seenStored)
	assert.Equal(t, "guarded", seenResult)
	assert.Equal(t, storedName, storedHostRow(t, db, host.ID).Name, "a refused guard writes nothing")
}

func TestProxyHostUpdateKeepsTheStoredLocationSetWhenNoneIsSent(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-kept", "merge-kept.example.com")

	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		h.Name = "kept locations"
		return nil
	}}
	before, written, err := service.updateByID(host.ID, patch, defaultPatchRun(true))
	require.NoError(t, err)
	assert.Len(t, before.Locations, 2)
	assert.Len(t, written.Locations, 2)
}

func TestProxyHostUpdateFullRowKeepsTheStoredIdentity(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)
	host, _ := seedRestoreHost(t, service, "merge-identity", "merge-identity.example.com")

	full := models.ProxyHost{
		ID:          host.ID,
		UUID:        "some-other-uuid",
		DomainNames: host.DomainNames,
		ForwardHost: host.ForwardHost,
		ForwardPort: 8181,
		Name:        "full row",
	}
	_, written, err := service.updateFullRow(&full, defaultPatchRun(true))
	require.NoError(t, err)
	assert.Equal(t, host.ID, written.Host.ID)
	assert.Equal(t, host.UUID, written.Host.UUID)
	assert.Equal(t, 8181, written.Host.ForwardPort)
	assert.Equal(t, "full row", written.Host.Name)
}

func TestProxyHostUpdateAsOfAMissingRowIsNil(t *testing.T) {
	t.Parallel()
	db := setupProxyHostTestDB(t)
	service := NewProxyHostService(db)

	assert.NoError(t, service.UpdateAs(&models.ProxyHost{ID: 999, DomainNames: "gone.example.com"}, true))
}

func TestPendingBasicAuthPasswordHashesOnce(t *testing.T) {
	t.Parallel()
	pending := NewPendingBasicAuthPassword("long enough password")
	first, err := pending.Hash()
	require.NoError(t, err)
	second, err := pending.Hash()
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.True(t, models.ValidBasicAuthPasswordHash(first))
}

func TestApplyBasicAuthPendingRefusesBeforeHashing(t *testing.T) {
	t.Parallel()
	username := "user"
	host := models.ProxyHost{}
	pending := NewPendingBasicAuthPassword("short")
	err := ApplyBasicAuthPending(&host, BasicAuthInput{Username: &username, Password: "short"}, pending)
	var refused *BasicAuthRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, BasicAuthRefusedPasswordTooShort, refused.Code)
	assert.Empty(t, host.BasicAuthPasswordHash)
}

func TestApplyBasicAuthPendingStoresTheHashAndUsername(t *testing.T) {
	t.Parallel()
	username := "user"
	host := models.ProxyHost{}
	pending := NewPendingBasicAuthPassword("long enough password")
	require.NoError(t, ApplyBasicAuthPending(&host, BasicAuthInput{Username: &username, Password: "long enough password"}, pending))
	assert.Equal(t, "user", host.BasicAuthUsername)
	hash, err := pending.Hash()
	require.NoError(t, err)
	assert.Equal(t, hash, host.BasicAuthPasswordHash)
}
