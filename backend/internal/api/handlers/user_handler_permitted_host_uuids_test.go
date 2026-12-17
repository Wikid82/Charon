package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
)

// hostAccessAdminRouter mounts the three host-access write routes and the read routes as an admin caller.
// Each request waits for its audit row to be written, so the next request's transaction never meets
// the audit worker's write on the shared in-memory database (SQLite reports "table is locked").
func hostAccessAdminRouter(handler *UserHandler, adminID uint) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Set("userID", adminID)
		c.Next()
		handler.securitySvc.Flush()
	})
	r.GET("/users", handler.ListUsers)
	r.GET("/users/:id", handler.GetUser)
	r.POST("/users", handler.CreateUser)
	r.POST("/users/invite", handler.InviteUser)
	r.PUT("/users/:id/permissions", handler.UpdateUserPermissions)
	return r
}

func hostAccessSend(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewBuffer(raw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// hostAccessSetup returns an admin, two proxy hosts with UUIDs, and a permissions target with one existing exception.
func hostAccessSetup(t *testing.T) (*UserHandler, *gorm.DB, uint, []models.ProxyHost, models.User) {
	t.Helper()
	handler, db := setupUserHandlerWithProxyHosts(t)

	admin := models.User{UUID: uuid.NewString(), Email: "host-admin@example.com", Role: models.RoleAdmin, Enabled: true}
	require.NoError(t, db.Create(&admin).Error)

	hosts := []models.ProxyHost{
		{UUID: uuid.NewString(), Name: "Host A", DomainNames: "a.example.com", Enabled: true},
		{UUID: uuid.NewString(), Name: "Host B", DomainNames: "b.example.com", Enabled: true},
	}
	for i := range hosts {
		require.NoError(t, db.Create(&hosts[i]).Error)
	}

	target := models.User{UUID: uuid.NewString(), Email: "target@example.com", Name: "Target", Enabled: true, PermissionMode: models.PermissionModeAllowAll}
	require.NoError(t, db.Create(&target).Error)
	require.NoError(t, db.Model(&target).Association("PermittedHosts").Append(&hosts[0]))

	return handler, db, admin.ID, hosts, target
}

func hostAccessBody(endpoint, email string, extra map[string]any) map[string]any {
	body := map[string]any{}
	if endpoint != "permissions" {
		body["email"] = email
		body["name"] = "Host Access User"
		body["password"] = "password123"
	}
	if endpoint == "permissions" {
		body["permission_mode"] = "deny_all"
	}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func hostAccessRoute(endpoint string, targetID uint) (method, path string) {
	switch endpoint {
	case "create":
		return http.MethodPost, "/users"
	case "invite":
		return http.MethodPost, "/users/invite"
	default:
		return http.MethodPut, fmt.Sprintf("/users/%d/permissions", targetID)
	}
}

func TestUserHostAccess_WritesAcceptPermittedHostUUIDs(t *testing.T) {
	handler, db, adminID, hosts, target := hostAccessSetup(t)
	r := hostAccessAdminRouter(handler, adminID)

	// The first host is sent twice, once with padding and upper case; both must collapse to one exception.
	dupes := []string{"  " + hosts[0].UUID + " ", hosts[0].UUID, hosts[1].UUID}

	w := hostAccessSend(t, r, http.MethodPost, "/users", hostAccessBody("create", "uuid-create@example.com", map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": dupes,
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var created models.User
	require.NoError(t, db.Preload("PermittedHosts").Where("email = ?", "uuid-create@example.com").First(&created).Error)
	assert.Len(t, created.PermittedHosts, 2)

	w = hostAccessSend(t, r, http.MethodPost, "/users/invite", hostAccessBody("invite", "uuid-invite@example.com", map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": []string{hosts[1].UUID},
	}))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var invited models.User
	require.NoError(t, db.Preload("PermittedHosts").Where("email = ?", "uuid-invite@example.com").First(&invited).Error)
	require.Len(t, invited.PermittedHosts, 1)
	assert.Equal(t, hosts[1].UUID, invited.PermittedHosts[0].UUID)

	w = hostAccessSend(t, r, http.MethodPut, fmt.Sprintf("/users/%d/permissions", target.ID), map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": []string{hosts[1].UUID},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated models.User
	require.NoError(t, db.Preload("PermittedHosts").First(&updated, target.ID).Error)
	require.Len(t, updated.PermittedHosts, 1)
	assert.Equal(t, hosts[1].UUID, updated.PermittedHosts[0].UUID)
}

func TestUserHostAccess_PermissionsEmptyArrayClearsExceptions(t *testing.T) {
	handler, db, adminID, _, target := hostAccessSetup(t)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodPut, fmt.Sprintf("/users/%d/permissions", target.ID), map[string]any{
		"permission_mode":      "allow_all",
		"permitted_host_uuids": []string{},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var updated models.User
	require.NoError(t, db.Preload("PermittedHosts").First(&updated, target.ID).Error)
	assert.Empty(t, updated.PermittedHosts)
}

// hostAccessBadInputs lists request bodies the write endpoints must refuse with 400. The valid UUID needs the seeded hosts.
func hostAccessBadInputs(hosts []models.ProxyHost) map[string]map[string]any {
	return map[string]map[string]any{
		"retired numeric field": {"permitted_hosts": []uint{1}},
		"retired field null":    {"permitted_hosts": nil},
		"retired field beside valid uuids": {
			"permitted_hosts":      []uint{1},
			"permitted_host_uuids": []string{hosts[0].UUID},
		},
		"malformed uuid":   {"permitted_host_uuids": []string{"not-a-uuid"}},
		"blank uuid":       {"permitted_host_uuids": []string{"   "}},
		"unknown valid id": {"permitted_host_uuids": []string{uuid.NewString()}},
	}
}

func TestUserHostAccess_RejectedWritesChangeNothing(t *testing.T) {
	for _, endpoint := range []string{"create", "invite", "permissions"} {
		handler, db, adminID, hosts, target := hostAccessSetup(t)
		for name, extra := range hostAccessBadInputs(hosts) {
			t.Run(endpoint+"/"+name, func(t *testing.T) {
				r := hostAccessAdminRouter(handler, adminID)

				const email = "rejected@example.com"
				method, path := hostAccessRoute(endpoint, target.ID)
				w := hostAccessSend(t, r, method, path, hostAccessBody(endpoint, email, extra))
				assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

				if endpoint == "permissions" {
					var unchanged models.User
					require.NoError(t, db.Preload("PermittedHosts").First(&unchanged, target.ID).Error)
					assert.Equal(t, models.PermissionModeAllowAll, unchanged.PermissionMode)
					require.Len(t, unchanged.PermittedHosts, 1)
					assert.Equal(t, hosts[0].UUID, unchanged.PermittedHosts[0].UUID)
					return
				}

				var count int64
				require.NoError(t, db.Model(&models.User{}).Where("email = ?", email).Count(&count).Error)
				assert.Zero(t, count, "a rejected write must not create the user")
			})
		}
	}
}

func TestUserHostAccess_GetUserReturnsUUIDs(t *testing.T) {
	handler, _, adminID, hosts, target := hostAccessSetup(t)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodGet, fmt.Sprintf("/users/%d", target.ID), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotContains(t, body, "permitted_hosts", "numeric host IDs and full host objects must not be serialized")
	assert.Equal(t, []any{hosts[0].UUID}, body["permitted_host_uuids"])
}

func TestUserHostAccess_GetUserEmptyListIsArray(t *testing.T) {
	handler, db, adminID, _, _ := hostAccessSetup(t)
	r := hostAccessAdminRouter(handler, adminID)
	bare := models.User{UUID: uuid.NewString(), Email: "bare@example.com", Name: "Bare", Enabled: true}
	require.NoError(t, db.Create(&bare).Error)

	w := hostAccessSend(t, r, http.MethodGet, fmt.Sprintf("/users/%d", bare.ID), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"permitted_host_uuids":[]`)
}

func TestUserHostAccess_ListUsersReturnsUUIDs(t *testing.T) {
	handler, _, adminID, hosts, _ := hostAccessSetup(t)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodGet, "/users", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var list []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	var found bool
	for _, u := range list {
		if u["email"] != "target@example.com" {
			continue
		}
		found = true
		assert.NotContains(t, u, "permitted_hosts")
		assert.Equal(t, []any{hosts[0].UUID}, u["permitted_host_uuids"])
	}
	assert.True(t, found)
}

func TestUserHostAccess_PermissionWriteInvalidatesDecisionCache(t *testing.T) {
	handler, db, adminID, hosts, target := hostAccessSetup(t)
	cache := newForwardAuthDecisionCache(db)
	before := cache.generation()

	r := hostAccessAdminRouter(handler, adminID)
	w := hostAccessSend(t, r, http.MethodPut, fmt.Sprintf("/users/%d/permissions", target.ID), map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": []string{hosts[1].UUID},
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Greater(t, cache.generation(), before, "a permission write must invalidate cached gateway decisions")
}

func TestNormalizedHostUUIDs(t *testing.T) {
	first := uuid.NewString()
	second := uuid.NewString()

	t.Run("trims, canonicalises and de-duplicates", func(t *testing.T) {
		got, err := permittedHostsRequest{PermittedHostUUIDs: []string{" " + first + " ", first, "  " + second}}.normalizedHostUUIDs()
		require.NoError(t, err)
		assert.Equal(t, []string{first, second}, got)
	})

	t.Run("absent list resolves to an empty slice", func(t *testing.T) {
		got, err := permittedHostsRequest{}.normalizedHostUUIDs()
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("retired field is refused even when null", func(t *testing.T) {
		_, err := permittedHostsRequest{RetiredPermittedHosts: json.RawMessage("null")}.normalizedHostUUIDs()
		assert.ErrorIs(t, err, errRetiredPermittedHostsField)
	})

	t.Run("malformed uuid is refused", func(t *testing.T) {
		_, err := permittedHostsRequest{PermittedHostUUIDs: []string{first, "nope"}}.normalizedHostUUIDs()
		assert.ErrorIs(t, err, errInvalidPermittedHostUUID)
	})
}

func TestUserHostAccess_PermittedHostsNotSerialized(t *testing.T) {
	raw, err := json.Marshal(models.User{PermittedHosts: []models.ProxyHost{{ID: 7, UUID: uuid.NewString(), Name: "leak"}}})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "permitted_hosts")
	assert.NotContains(t, string(raw), "leak")
}

// failProxyHostLookups makes every proxy host query fail, standing in for a database error during host resolution.
func failProxyHostLookups(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail_proxy_host_lookup", func(tx *gorm.DB) {
		if tx.Statement.Table == "proxy_hosts" {
			_ = tx.AddError(errors.New("simulated proxy host lookup failure"))
		}
	}))
}

// dropPermittedHostsJoin removes the join table so the association replace fails after the lookup succeeds.
func dropPermittedHostsJoin(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec("DROP TABLE IF EXISTS user_permitted_hosts").Error)
}

func TestUserHostAccess_LookupFailureRollsBackCreate(t *testing.T) {
	handler, db, adminID, hosts, _ := hostAccessSetup(t)
	failProxyHostLookups(t, db)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodPost, "/users", hostAccessBody("create", "lookup-fail@example.com", map[string]any{
		"permitted_host_uuids": []string{hosts[0].UUID},
	}))
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	var count int64
	require.NoError(t, db.Model(&models.User{}).Where("email = ?", "lookup-fail@example.com").Count(&count).Error)
	assert.Zero(t, count, "a failed host lookup must roll back the user insert")
}

func TestUserHostAccess_LookupFailureRollsBackInvite(t *testing.T) {
	handler, db, adminID, hosts, _ := hostAccessSetup(t)
	failProxyHostLookups(t, db)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodPost, "/users/invite", hostAccessBody("invite", "invite-lookup-fail@example.com", map[string]any{
		"permitted_host_uuids": []string{hosts[0].UUID},
	}))
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	var count int64
	require.NoError(t, db.Model(&models.User{}).Where("email = ?", "invite-lookup-fail@example.com").Count(&count).Error)
	assert.Zero(t, count, "a failed host lookup must roll back the invited user")
}

func TestUserHostAccess_LookupFailureLeavesPermissionsUnchanged(t *testing.T) {
	handler, db, adminID, hosts, target := hostAccessSetup(t)
	failProxyHostLookups(t, db)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodPut, fmt.Sprintf("/users/%d/permissions", target.ID), map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": []string{hosts[1].UUID},
	})
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	var unchanged models.User
	require.NoError(t, db.First(&unchanged, target.ID).Error)
	assert.Equal(t, models.PermissionModeAllowAll, unchanged.PermissionMode)
}

func TestUserHostAccess_ReplaceFailureRollsBackPermissions(t *testing.T) {
	handler, db, adminID, hosts, target := hostAccessSetup(t)
	dropPermittedHostsJoin(t, db)
	r := hostAccessAdminRouter(handler, adminID)

	w := hostAccessSend(t, r, http.MethodPut, fmt.Sprintf("/users/%d/permissions", target.ID), map[string]any{
		"permission_mode":      "deny_all",
		"permitted_host_uuids": []string{hosts[1].UUID},
	})
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())

	var unchanged models.User
	require.NoError(t, db.First(&unchanged, target.ID).Error)
	assert.Equal(t, models.PermissionModeAllowAll, unchanged.PermissionMode, "the mode update must roll back with the failed replace")
}

func TestUserHostAccess_ReplaceFailureRollsBackCreateAndInvite(t *testing.T) {
	handler, db, adminID, hosts, _ := hostAccessSetup(t)
	dropPermittedHostsJoin(t, db)
	r := hostAccessAdminRouter(handler, adminID)

	for _, tc := range []struct{ endpoint, email string }{
		{"create", "replace-create@example.com"},
		{"invite", "replace-invite@example.com"},
	} {
		w := hostAccessSend(t, r, http.MethodPost, map[string]string{"create": "/users", "invite": "/users/invite"}[tc.endpoint],
			hostAccessBody(tc.endpoint, tc.email, map[string]any{"permitted_host_uuids": []string{hosts[0].UUID}}))
		assert.Equal(t, http.StatusInternalServerError, w.Code, tc.endpoint+": "+w.Body.String())

		var count int64
		require.NoError(t, db.Model(&models.User{}).Where("email = ?", tc.email).Count(&count).Error)
		assert.Zero(t, count, tc.endpoint+" must roll back the user insert")
	}
}
