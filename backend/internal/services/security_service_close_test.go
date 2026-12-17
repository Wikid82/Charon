package services

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// LogAudit after Close must not send on the closed channel. It persists the audit on the caller's goroutine, so the
// row is visible as soon as LogAudit returns, without a Flush.
func TestSecurityService_LogAuditAfterClosePersistsSynchronously(t *testing.T) {
	tests := []struct {
		name  string
		close int
	}{
		{name: "after one close", close: 1},
		{name: "after two closes", close: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := setupSecurityTestDB(t)
			svc := NewSecurityService(db)
			for range tt.close {
				svc.Close()
			}

			audit := &models.SecurityAudit{Actor: "tester", Action: "after-close", EventCategory: "test"}
			require.NotPanics(t, func() {
				require.NoError(t, svc.LogAudit(audit))
			})

			var count int64
			require.NoError(t, db.Model(&models.SecurityAudit{}).Where("action = ?", "after-close").Count(&count).Error)
			assert.Equal(t, int64(1), count)
			assert.Zero(t, svc.pendingAudits.Load())
		})
	}
}
