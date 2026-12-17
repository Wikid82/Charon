package services

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// When the audit cannot be queued (here: the service is closed), LogAudit persists on the caller's goroutine. A
// persist failure must come back to the caller rather than being dropped.
func TestSecurityService_LogAuditReturnsSynchronousPersistFailure(t *testing.T) {
	db := setupSecurityTestDB(t)
	svc := NewSecurityService(db)
	svc.Close()

	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:fail_audit_insert", func(tx *gorm.DB) {
		if tx.Statement.Table == "security_audits" {
			_ = tx.AddError(errors.New("injected insert failure"))
		}
	}))

	err := svc.LogAudit(&models.SecurityAudit{Actor: "tester", Action: "sync-failure", EventCategory: "test"})
	assert.ErrorContains(t, err, "persist audit synchronously")
	assert.ErrorContains(t, err, "injected insert failure")
	assert.Zero(t, svc.pendingAudits.Load(), "a failed synchronous persist must release its pending count")
}
