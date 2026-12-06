package services

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// createManualBackupForTest takes an unencrypted manual backup through
// CreateBackupWithOptions and returns the archive filename. Tests that expect
// a failure call CreateBackupWithOptions directly instead.
func createManualBackupForTest(t *testing.T, svc *BackupService) string {
	t.Helper()
	record, err := svc.CreateBackupWithOptions(BackupOptions{Type: "manual"})
	require.NoError(t, err)
	return record.Filename
}
