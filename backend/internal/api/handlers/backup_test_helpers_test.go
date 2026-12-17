package handlers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/services"
)

// createManualBackupForTest takes an unencrypted manual backup through
// CreateBackupWithOptions and returns the archive filename.
func createManualBackupForTest(t *testing.T, svc *services.BackupService) string {
	t.Helper()
	record, err := svc.CreateBackupWithOptions(services.BackupOptions{Type: "manual"})
	require.NoError(t, err)
	return record.Filename
}
