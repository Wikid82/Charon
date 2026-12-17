package services

import (
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// ErrProxyHostNotFound is returned when the proxy host to update does not exist.
var ErrProxyHostNotFound = errors.New("proxy host not found")

// ErrProxyHostChangedDuringSave is returned when other requests kept changing the forward names of a host while an
// update was being checked, on every attempt.
var ErrProxyHostChangedDuringSave = errors.New("the proxy host was changed by another request; reload and try again")

// ErrHostStorage marks a failed read or write of stored host rows during a host write. Handlers answer it with 500
// and never show the underlying error.
var ErrHostStorage = errors.New("proxy host storage")

// proxyHostUpdateAttempts is how many times an update re-runs its checks when the forward names of the host moved
// between the pre-lock read and the locked read.
const proxyHostUpdateAttempts = 3

// errForwardNamesChanged reports, inside the attempt loop, that the forward names of the row read in the lock are not
// the names that were preflighted. The attempt is repeated after the lock is released.
var errForwardNamesChanged = errors.New("forward names changed before the write lock")

// ProxyHostPatch is the change one update makes to a stored proxy host.
//
// Apply sets the requested fields on the row. It runs on a copy of the stored row outside the write lock and again on
// the row read inside it, so it must depend only on its argument and on values computed once by the caller. Apply and
// Guard never query the database: the store uses a single-connection pool and the locked run holds that connection, so
// a query through the service from inside them would wait forever. Lookups (reference uuids, the password hash) are
// computed before the call and captured by the closure.
//
// Locations, when non-nil, is the location set the request sends; nil keeps the stored set. Guard, when set, runs after
// the change with the stored row and the result and may refuse it.
type ProxyHostPatch struct {
	Apply     func(host *models.ProxyHost) error
	Guard     func(stored, result *models.ProxyHost) error
	Locations *[]models.Location
}

// namePreflight collects the name verdicts for the forward targets of a host. It runs outside the write lock.
type namePreflight func(host *models.ProxyHost) forwardVerdicts

// patchRun configures one run of updateByID.
type patchRun struct {
	admin      bool
	preflight  namePreflight
	attempts   int
	changedErr error  // returned when every attempt saw a changed forward-name set
	beforeLock func() // test hook, nil in production; runs after the pre-lock checks and before the lock
}

// defaultPatchRun is the run of an API update: the real name preflight, proxyHostUpdateAttempts attempts and the
// changed-during-save error.
func defaultPatchRun(admin bool) patchRun {
	return patchRun{admin: admin, preflight: preflightHostNames, attempts: proxyHostUpdateAttempts, changedErr: ErrProxyHostChangedDuringSave}
}

// hostStorageError wraps a failed storage operation so handlers can tell it from a refused value.
func hostStorageError(err error) error {
	return fmt.Errorf("%w: %w", ErrHostStorage, err)
}

// readHostForUpdate reads the stored row and its locations through db. A missing row is ErrProxyHostNotFound; any
// other failure is a storage error.
func readHostForUpdate(db *gorm.DB, id uint) (ProxyHostSnapshot, error) {
	snap, err := readProxyHostSnapshot(db, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ProxyHostSnapshot{}, ErrProxyHostNotFound
	}
	if err != nil {
		return ProxyHostSnapshot{}, hostStorageError(err)
	}
	return snap, nil
}

// planHost returns the row that a patch leaves for stored: a copy of the stored row with its locations, the change
// applied, the sent location set merged into the stored one when the patch sends one, and the guard run. stored is not
// modified.
func planHost(stored ProxyHostSnapshot, patch ProxyHostPatch) (models.ProxyHost, error) {
	result := stored.Host
	result.Locations = slices.Clone(stored.Locations)
	if patch.Apply != nil {
		if err := patch.Apply(&result); err != nil {
			return models.ProxyHost{}, err
		}
	}
	if patch.Locations != nil {
		result.Locations = mergeLocationSet(stored.Host.ID, stored.Locations, *patch.Locations)
	}
	if patch.Guard != nil {
		if err := patch.Guard(&stored.Host, &result); err != nil {
			return models.ProxyHost{}, err
		}
	}
	return result, nil
}

// withHostWriteLock runs fn in a write-locked transaction. An error fn returns is passed through as it is; any other
// error (taking the lock, committing) is a storage failure and is wrapped in ErrHostStorage.
func (s *ProxyHostService) withHostWriteLock(fn func(tx *gorm.DB) error) error {
	var fnErr error
	err := WithWriteLock(s.db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		fnErr = fn(tx)
		return fnErr
	})
	if err != nil && !errors.Is(err, fnErr) {
		return hostStorageError(err)
	}
	return err
}

// UpdateByUUIDAsSnapshot looks up the host by uuid and runs the update with the default run.
func (s *ProxyHostService) UpdateByUUIDAsSnapshot(hostUUID string, admin bool, patch ProxyHostPatch) (before, written ProxyHostSnapshot, err error) {
	var row models.ProxyHost
	if findErr := s.db.Select("id").Where("uuid = ?", hostUUID).First(&row).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return ProxyHostSnapshot{}, ProxyHostSnapshot{}, ErrProxyHostNotFound
		}
		return ProxyHostSnapshot{}, ProxyHostSnapshot{}, hostStorageError(findErr)
	}
	return s.updateByID(row.ID, patch, defaultPatchRun(admin))
}

// updateByID reads the stored host, applies patch, checks the result and writes it in one write-locked transaction. It
// returns the stored state before the write and the state the write left. A missing row returns ErrProxyHostNotFound.
// When the forward names change between the pre-lock read and the lock, the attempt is repeated, up to run.attempts.
func (s *ProxyHostService) updateByID(id uint, patch ProxyHostPatch, run patchRun) (before, written ProxyHostSnapshot, err error) {
	for range run.attempts {
		before, written, err = s.updateAttempt(id, patch, run)
		if errors.Is(err, errForwardNamesChanged) {
			continue
		}
		if err == nil {
			written.Host.RefreshBasicAuthState()
			s.invalidateCertCache()
		}
		return before, written, err
	}
	return ProxyHostSnapshot{}, ProxyHostSnapshot{}, run.changedErr
}

// updateAttempt is one pass of updateByID: the change is planned and preflighted on a copy outside the lock, then the
// stored row is read again, the change is planned again, and the names are compared before the checks and the write.
func (s *ProxyHostService) updateAttempt(id uint, patch ProxyHostPatch, run patchRun) (before, written ProxyHostSnapshot, err error) {
	planned, err := readHostForUpdate(s.db, id)
	if err != nil {
		return ProxyHostSnapshot{}, ProxyHostSnapshot{}, err
	}
	preview, err := planHost(planned, patch)
	if err != nil {
		return ProxyHostSnapshot{}, ProxyHostSnapshot{}, err
	}
	names := forwardNameSet(&preview)
	verdicts := run.preflight(&preview)
	if run.beforeLock != nil {
		run.beforeLock()
	}

	err = s.withHostWriteLock(func(tx *gorm.DB) error {
		current, readErr := readHostForUpdate(tx, id)
		if readErr != nil {
			return readErr
		}
		next, planErr := planHost(current, patch)
		if planErr != nil {
			return planErr
		}
		if !slices.Equal(forwardNameSet(&next), names) {
			return errForwardNamesChanged
		}
		write := hostWrite{excludeID: id, admin: run.admin, verdicts: verdicts, baseline: baselineOf(current)}
		if checkErr := s.checkHostWrite(tx, &next, write); checkErr != nil {
			return checkErr
		}
		if writeErr := writeHostRow(tx, &next); writeErr != nil {
			return hostStorageError(writeErr)
		}
		if patch.Locations != nil {
			if locErr := writeLocationSet(tx, id, next.Locations); locErr != nil {
				return locErr
			}
		}
		left, leftErr := readProxyHostSnapshot(tx, id)
		if leftErr != nil {
			return hostStorageError(leftErr)
		}
		before, written = current, left
		return nil
	})
	if err != nil {
		return ProxyHostSnapshot{}, ProxyHostSnapshot{}, err
	}
	return before, written, nil
}

// updateFullRow saves host as the whole row: every column of host replaces the stored one, except the id, uuid and
// creation time. A non-nil host.Locations is merged into the stored set as an API update merges its list; nil keeps
// the stored set. A row that is gone returns ErrProxyHostNotFound. Trusted
// callers and tests use it; HTTP updates go through UpdateByUUIDAsSnapshot.
func (s *ProxyHostService) updateFullRow(host *models.ProxyHost, run patchRun) (before, written ProxyHostSnapshot, err error) {
	patch := ProxyHostPatch{Apply: func(h *models.ProxyHost) error {
		id, uid, created, locations := h.ID, h.UUID, h.CreatedAt, h.Locations
		*h = *host
		h.ID, h.UUID, h.CreatedAt, h.Locations = id, uid, created, locations
		return nil
	}}
	if host.Locations != nil {
		patch.Locations = &host.Locations
	}
	before, written, err = s.updateByID(host.ID, patch, run)
	if err == nil {
		host.RefreshBasicAuthState()
	}
	return before, written, err
}

// Update validates and updates an existing proxy host with the whole row. It is the trusted internal entry point and
// applies no admin-only field restriction. A row that is gone is not an error. HTTP handlers use UpdateByUUIDAsSnapshot.
func (s *ProxyHostService) Update(host *models.ProxyHost) error {
	return s.UpdateAs(host, true)
}

// UpdateAs is Update on behalf of a caller. When admin is false, the admin-only fields must match the stored row.
func (s *ProxyHostService) UpdateAs(host *models.ProxyHost, admin bool) error {
	_, _, err := s.updateFullRow(host, defaultPatchRun(admin))
	if errors.Is(err, ErrProxyHostNotFound) {
		return nil
	}
	return err
}
