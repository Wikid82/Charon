package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/styxworks/charon/backend/internal/models"
)

// postNewUserJSON posts body to path on r and returns the recorder.
func postNewUserJSON(t *testing.T, r *gin.Engine, path string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestCreateUser_PermissionModeDefaultsByRole(t *testing.T) {
	tests := []struct {
		name string
		role string
		want models.PermissionMode
	}{
		{name: "passthrough starts with nothing granted", role: "passthrough", want: models.PermissionModeDenyAll},
		{name: "user keeps allow_all", role: "user", want: models.PermissionModeAllowAll},
		{name: "admin keeps allow_all", role: "admin", want: models.PermissionModeAllowAll},
		{name: "omitted role defaults to user and allow_all", role: "", want: models.PermissionModeAllowAll},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openDuplicateInviteDB(t)
			r := adminCreateRouter(newUserHandlerForTest(t, db, nil))
			email := "create-default-" + tt.role + "@example.com"

			w := postNewUserJSON(t, r, "/users", map[string]any{
				"email": email, "name": "Created", "password": "create-password-1", "role": tt.role,
			})
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

			var user models.User
			require.NoError(t, db.Where("email = ?", email).First(&user).Error)
			assert.Equal(t, tt.want, user.PermissionMode)
		})
	}
}

func TestCreateUser_ExplicitPermissionModeIsHonored(t *testing.T) {
	db := openDuplicateInviteDB(t)
	r := adminCreateRouter(newUserHandlerForTest(t, db, nil))

	w := postNewUserJSON(t, r, "/users", map[string]any{
		"email": "create-explicit@example.com", "name": "Created", "password": "create-password-1",
		"role": "passthrough", "permission_mode": "allow_all",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var user models.User
	require.NoError(t, db.Where("email = ?", "create-explicit@example.com").First(&user).Error)
	assert.Equal(t, models.PermissionModeAllowAll, user.PermissionMode)
}

func TestCreateUser_InvalidPermissionModeReturnsBadRequest(t *testing.T) {
	db := openDuplicateInviteDB(t)
	r := adminCreateRouter(newUserHandlerForTest(t, db, nil))

	w := postNewUserJSON(t, r, "/users", map[string]any{
		"email": "create-invalid@example.com", "name": "Created", "password": "create-password-1",
		"role": "user", "permission_mode": "foo",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid permission mode")

	var count int64
	require.NoError(t, db.Model(&models.User{}).Where("email = ?", "create-invalid@example.com").Count(&count).Error)
	assert.Equal(t, int64(0), count, "invalid input must not create a row")
}

func TestInviteUser_PermissionModeDefaultsByRole(t *testing.T) {
	tests := []struct {
		name string
		role string
		want models.PermissionMode
	}{
		{name: "passthrough starts with nothing granted", role: "passthrough", want: models.PermissionModeDenyAll},
		{name: "user keeps allow_all", role: "user", want: models.PermissionModeAllowAll},
		{name: "admin keeps allow_all", role: "admin", want: models.PermissionModeAllowAll},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := openDuplicateInviteDB(t)
			r := adminInviteRouter(newUserHandlerForTest(t, db, nil))
			email := "invite-default-" + tt.role + "@example.com"

			w := postNewUserJSON(t, r, "/users/invite", map[string]any{"email": email, "role": tt.role})
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

			var user models.User
			require.NoError(t, db.Where("email = ?", email).First(&user).Error)
			assert.Equal(t, tt.want, user.PermissionMode)
		})
	}
}

func TestInviteUser_ExplicitPermissionModeIsHonored(t *testing.T) {
	db := openDuplicateInviteDB(t)
	r := adminInviteRouter(newUserHandlerForTest(t, db, nil))

	w := postNewUserJSON(t, r, "/users/invite", map[string]any{
		"email": "invite-explicit@example.com", "role": "passthrough", "permission_mode": "allow_all",
	})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var user models.User
	require.NoError(t, db.Where("email = ?", "invite-explicit@example.com").First(&user).Error)
	assert.Equal(t, models.PermissionModeAllowAll, user.PermissionMode)
}

func TestInviteUser_InvalidPermissionModeReturnsBadRequest(t *testing.T) {
	db := openDuplicateInviteDB(t)
	r := adminInviteRouter(newUserHandlerForTest(t, db, nil))

	w := postNewUserJSON(t, r, "/users/invite", map[string]any{
		"email": "invite-invalid@example.com", "role": "user", "permission_mode": "foo",
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "Invalid permission mode")

	var count int64
	require.NoError(t, db.Model(&models.User{}).Where("email = ?", "invite-invalid@example.com").Count(&count).Error)
	assert.Equal(t, int64(0), count, "invalid input must not create a row")
}

func TestResolveNewUserPermissionMode(t *testing.T) {
	tests := []struct {
		name      string
		role      models.UserRole
		requested string
		want      models.PermissionMode
		wantOK    bool
	}{
		{name: "passthrough with no request is deny_all", role: models.RolePassthrough, want: models.PermissionModeDenyAll, wantOK: true},
		{name: "user with no request is allow_all", role: models.RoleUser, want: models.PermissionModeAllowAll, wantOK: true},
		{name: "admin with no request is allow_all", role: models.RoleAdmin, want: models.PermissionModeAllowAll, wantOK: true},
		{name: "valid request is honored", role: models.RolePassthrough, requested: "allow_all", want: models.PermissionModeAllowAll, wantOK: true},
		{name: "deny_all request is honored", role: models.RoleUser, requested: "deny_all", want: models.PermissionModeDenyAll, wantOK: true},
		{name: "invalid request is rejected", role: models.RoleUser, requested: "foo", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := resolveNewUserPermissionMode(tt.role, tt.requested)
			assert.Equal(t, tt.wantOK, ok)
			if tt.wantOK {
				assert.Equal(t, tt.want, got)
			}
		})
	}
}
