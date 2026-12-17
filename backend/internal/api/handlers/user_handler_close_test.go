package handlers

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// TestUserHandlerClose_DrainsAuditWorker pins the handler lifecycle: the audit worker it owns must finish
// its queued writes before Close returns, so a test that closes the handler before its database cannot leave
// a goroutine writing to a connection that is being torn down.
func TestUserHandlerClose_DrainsAuditWorker(t *testing.T) {
	db := openDuplicateInviteDB(t)
	h := NewUserHandler(db, nil)
	r := adminCreateRouter(h)

	w := postNewUserJSON(t, r, "/users", map[string]any{
		"email": "close-drain@example.com", "name": "Created", "password": "create-password-1", "role": "user",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	h.Close()

	var count int64
	require.NoError(t, db.Model(&models.SecurityAudit{}).Where("action = ?", "user_create").Count(&count).Error)
	assert.Equal(t, int64(1), count, "the create-user audit must be persisted before Close returns")

	h.Close()
}

// newUserHandlerForTest builds a UserHandler whose audit worker is closed when the test ends. Create the database
// before calling it, so the handler is closed before the database.
func newUserHandlerForTest(t *testing.T, db *gorm.DB, auth *services.AuthService) *UserHandler {
	t.Helper()
	h := NewUserHandler(db, auth)
	t.Cleanup(h.Close)
	return h
}
