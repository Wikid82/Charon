package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/Wikid82/charon/backend/internal/logger"
	"github.com/Wikid82/charon/backend/internal/models"
)

// importNameBudget bounds the name lookups of one import. It is shared by every
// host the import writes, so a slow resolver cannot stretch an import without limit.
const importNameBudget = 30 * time.Second

// ImportNameBudget is the name-lookup budget of one import. Once the budget is spent,
// the names of the remaining hosts are accepted without a check, and the import
// reports one count when it closes. No host, name or address is recorded.
type ImportNameBudget struct {
	ctx            context.Context
	cancel         context.CancelFunc
	uncheckedHosts int
}

// NewImportNameBudget starts the budget for one import. Call Close when the import ends.
func NewImportNameBudget() *ImportNameBudget {
	ctx, cancel := context.WithTimeout(context.Background(), importNameBudget)
	return &ImportNameBudget{ctx: ctx, cancel: cancel}
}

// Close ends the budget and, when some names went unchecked, logs one warning with the count.
func (b *ImportNameBudget) Close() {
	if b == nil {
		return
	}
	b.cancel()
	if b.uncheckedHosts > 0 {
		logger.Log().WithField("unchecked_hosts", b.uncheckedHosts).
			Warn("Import: name checks were skipped after the import time budget ran out")
	}
}

// preflight collects the name verdicts of one host within the import budget. Names
// whose lookup did not finish in time are dropped from the verdicts, so the host
// is checked on its literal addresses only.
func (b *ImportNameBudget) preflight(host *models.ProxyHost) forwardVerdicts {
	if b.ctx.Err() != nil {
		b.uncheckedHosts++
		return forwardVerdicts{policy: probePolicy(), names: map[string]nameVerdict{}}
	}
	v := preflightForwardNames(b.ctx, forwardNamesOf(host))
	if b.ctx.Err() != nil {
		unresolved := false
		for name, nv := range v.names {
			if nv.err != nil {
				delete(v.names, name)
				unresolved = true
			}
		}
		if unresolved {
			b.uncheckedHosts++
		}
	}
	return v
}

// CreateImported is CreateAs for an import host, with the import's name budget. sentKeys are the JSON keys the import
// sets on purpose, so a column default does not replace them (see CreateKeepingSent).
func (s *ProxyHostService) CreateImported(b *ImportNameBudget, host *models.ProxyHost, sentKeys ...string) error {
	_, err := s.createChecked(host, true, b.preflight(host), sentKeys...)
	return err
}

// ErrImportHostChanged reports a host whose forward names changed on both attempts of one overwrite.
//
//nolint:staticcheck // ST1005: user-facing text shown verbatim in the import result
var ErrImportHostChanged = errors.New("This host changed during the import. Run the import again.")

// importOverwriteAttempts bounds how often an overwrite re-merges after the forward names of the host moved.
const importOverwriteAttempts = 2

// Protection change codes reported when an import replaces a host (see MergeImportedHost).
const (
	ImportChangeBasicAuthAdded            = "basic_auth_added"
	ImportChangeBasicAuthReplaced         = "basic_auth_replaced"
	ImportChangeBasicAuthNotAppliedSignIn = "basic_auth_not_applied_sign_in"
	ImportChangeHostSwitchedOff           = "host_switched_off"
)

// ImportedHostUpdate is what an import may change on an existing host.
type ImportedHostUpdate struct {
	Name             string // "" or equal to the stored name: no change
	ForwardScheme    string
	ForwardHost      string
	ForwardPort      int
	SSLForced        bool
	WebsocketSupport bool
	BasicAuth        *ImportedBasicAuth // nil keeps the stored prompt
	// PromptNotImported is set when the file has a password prompt that could not be imported (D5).
	PromptNotImported bool
}

// ImportedBasicAuth is the password prompt a file carries for a host.
type ImportedBasicAuth struct {
	Username     string
	PasswordHash string
}

// HasGate reports whether a host asks for a login: a password prompt or Charon sign-in. An access list only filters
// addresses, so it is not a gate.
func HasGate(h *models.ProxyHost) bool {
	return h.BasicAuthEnabled || h.ForwardAuthEnabled
}

// MergeImportedHost applies upd to stored and returns the merged host and the protection change codes. Upstream fields
// and the name come from the import; the password prompt follows the sign-in rule; every other setting, including the
// locations, is kept. A host whose file prompt could not be imported is switched off unless the merged host still has
// a gate (D5). It does not touch the store.
func MergeImportedHost(stored models.ProxyHost, upd ImportedHostUpdate) (merged models.ProxyHost, codes []string) {
	merged = stored
	merged.ForwardScheme = upd.ForwardScheme
	merged.ForwardHost = upd.ForwardHost
	merged.ForwardPort = upd.ForwardPort
	merged.SSLForced = upd.SSLForced
	merged.WebsocketSupport = upd.WebsocketSupport
	if upd.Name != "" && upd.Name != stored.Name {
		merged.Name = upd.Name
	}
	if upd.BasicAuth != nil {
		codes = mergeImportedBasicAuth(&merged, *upd.BasicAuth)
	}
	if upd.PromptNotImported && merged.Enabled && !HasGate(&merged) {
		merged.Enabled = false
		codes = append(codes, ImportChangeHostSwitchedOff)
	}
	return merged, codes
}

// mergeImportedBasicAuth applies the file's password prompt to merged under the sign-in rule (D2) and returns its
// change code.
func mergeImportedBasicAuth(merged *models.ProxyHost, prompt ImportedBasicAuth) []string {
	if merged.ForwardAuthEnabled {
		return []string{ImportChangeBasicAuthNotAppliedSignIn}
	}
	code := ImportChangeBasicAuthAdded
	if merged.BasicAuthEnabled {
		code = ImportChangeBasicAuthReplaced
	}
	merged.BasicAuthEnabled = true
	merged.BasicAuthUsername = prompt.Username
	merged.BasicAuthPasswordHash = prompt.PasswordHash
	return []string{code}
}

// forwardNameSet returns the sorted, de-duplicated forward names of host (see forwardNamesOf).
func forwardNameSet(host *models.ProxyHost) []string {
	names := forwardNamesOf(host)
	slices.Sort(names)
	return slices.Compact(names)
}

// OverwriteImported merges upd onto the stored host id and writes it through the same checks as an update. The forward
// names of the merged host are preflighted before the write lock. If they changed while the lock was being taken, the
// merge runs once more; a second change returns ErrImportHostChanged.
func (s *ProxyHostService) OverwriteImported(b *ImportNameBudget, id uint, upd ImportedHostUpdate) error {
	return s.overwriteImported(b, id, upd, nil)
}

// overwriteImported is OverwriteImported with beforeLock, when set, run after the name lookups and before the lock.
func (s *ProxyHostService) overwriteImported(b *ImportNameBudget, id uint, upd ImportedHostUpdate, beforeLock func()) error {
	for attempt := 1; attempt <= importOverwriteAttempts; attempt++ {
		changed, err := s.overwriteOnce(b, id, upd, beforeLock)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
	}
	return ErrImportHostChanged
}

// overwriteOnce runs one preflight and one locked write. It reports changed when the forward names moved before the
// lock was taken, and then writes nothing.
func (s *ProxyHostService) overwriteOnce(b *ImportNameBudget, id uint, upd ImportedHostUpdate, beforeLock func()) (bool, error) {
	var stored models.ProxyHost
	if err := s.db.Preload("Locations").First(&stored, id).Error; err != nil {
		return false, fmt.Errorf("load host %d for import: %w", id, err)
	}
	planned, _ := MergeImportedHost(stored, upd)
	verdicts := b.preflight(&planned)
	names := forwardNameSet(&planned)
	if beforeLock != nil {
		beforeLock()
	}

	var merged models.ProxyHost
	changed := false
	err := WithWriteLock(s.db, &models.ProxyHost{}, func(tx *gorm.DB) error {
		var current models.ProxyHost
		if err := tx.Preload("Locations").First(&current, id).Error; err != nil {
			return fmt.Errorf("reload host %d for import: %w", id, err)
		}
		merged, _ = MergeImportedHost(current, upd)
		if !slices.Equal(forwardNameSet(&merged), names) {
			changed = true
			return nil
		}
		if err := s.checkHostWrite(tx, &merged, id, true, verdicts); err != nil {
			return err
		}
		return writeHostRow(tx, &merged, false)
	})
	if err != nil {
		return false, err
	}
	if changed {
		return true, nil
	}
	merged.RefreshBasicAuthState()
	s.invalidateCertCache()
	return false, nil
}
