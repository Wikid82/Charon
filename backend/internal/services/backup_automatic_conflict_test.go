package services

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A safety backup requested while another backup or restore holds the backup
// lock must keep ErrBackupInProgress in its chain, so callers can answer with a
// conflict instead of a server error.
func TestCreateAutomaticBackup_WhileLockHeldKeepsErrBackupInProgress(t *testing.T) {
	svc := newHardeningTestService(t)
	svc.mu.Lock()
	defer svc.mu.Unlock()

	_, err := svc.CreateAutomaticBackup("pre_delete")
	require.ErrorIs(t, err, ErrBackupInProgress)
}
