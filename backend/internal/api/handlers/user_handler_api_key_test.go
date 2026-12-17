package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/api/middleware"
	"github.com/styxworks/charon/backend/internal/models"
)

// apiKeyHandlerFixture is a user handler over a migrated database with one signed-in user.
type apiKeyHandlerFixture struct {
	t    *testing.T
	db   *gorm.DB
	h    *UserHandler
	user *models.User
}

func newAPIKeyHandlerFixture(t *testing.T, role models.UserRole) *apiKeyHandlerFixture {
	t.Helper()
	db := OpenTestDB(t)
	// One connection, as in production (database.Connect). The audit writer runs in the background; with several
	// connections on a shared-cache memory database its write locks the table and a revoke fails with
	// "database table is locked".
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.SecurityAudit{}, &models.Setting{}))
	u := &models.User{UUID: uuid.NewString(), Email: uuid.NewString() + "@example.com", Name: "Owner", Role: role, Enabled: true}
	require.NoError(t, u.SetPassword("correct-password"))
	require.NoError(t, db.Create(u).Error)
	h := newUserHandlerForTest(t, db, nil)
	t.Cleanup(h.securitySvc.Close)
	return &apiKeyHandlerFixture{t: t, db: db, h: h, user: u}
}

// ctx returns a request context for the fixture user. kind is the credential that signed the request in.
func (f *apiKeyHandlerFixture) ctx(w *httptest.ResponseRecorder, kind middleware.CredentialKind) *gin.Context {
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/user/api-key", http.NoBody)
	c.Request.Header.Set("User-Agent", "api-key-test")
	middleware.SetCaller(c, f.user.ID, string(f.user.Role))
	middleware.SetCallerCredential(c, kind)
	return c
}

func (f *apiKeyHandlerFixture) reload() models.User {
	f.t.Helper()
	var u models.User
	require.NoError(f.t, f.db.First(&u, f.user.ID).Error)
	return u
}

func (f *apiKeyHandlerFixture) audits(action string) []models.SecurityAudit {
	f.t.Helper()
	f.h.securitySvc.Flush()
	var rows []models.SecurityAudit
	require.NoError(f.t, f.db.Where("action = ?", action).Find(&rows).Error)
	return rows
}

func decodeObject(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestUserHandler_RegenerateAPIKey_ReturnsKeyOnceAndStoresHash(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)
	w := httptest.NewRecorder()

	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))

	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := decodeObject(t, w)
	assert.ElementsMatch(t, []string{"api_key", "api_key_prefix", "api_key_created_at"}, sortedKeys(body),
		"the response carries exactly the key, its prefix and its creation time")
	key, _ := body["api_key"].(string)
	assert.True(t, strings.HasPrefix(key, "charon_"))
	assert.Len(t, key, len("charon_")+43)
	assert.Equal(t, key[:12], body["api_key_prefix"])

	stored := f.reload()
	require.NotNil(t, stored.APIKeyHash)
	assert.NotEqual(t, key, *stored.APIKeyHash, "only the hash is stored")
	assert.NotContains(t, *stored.APIKeyHash, key)
	assert.Equal(t, key[:12], stored.APIKeyPrefix)
	assert.Nil(t, stored.LegacyAPIKey)
}

func TestUserHandler_RegenerateAPIKey_AuditsCreateThenRegenerate(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)

	w := httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))
	require.Equal(t, http.StatusOK, w.Code)
	created := f.audits("api_key_created")
	require.Len(t, created, 1)
	assert.Equal(t, fmt.Sprintf("user:%d", f.user.ID), created[0].Actor)
	assert.Equal(t, f.user.UUID, created[0].ResourceUUID)
	assert.Equal(t, "api-key-test", created[0].UserAgent)

	w = httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, f.audits("api_key_regenerated"), 1)
	assert.Len(t, f.audits("api_key_created"), 1, "a replacement is not a second creation")
}

func TestUserHandler_RegenerateAPIKey_AuditAndResponseNeverHoldTheKey(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)
	w := httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))
	key := decodeObject(t, w)["api_key"].(string)
	stored := f.reload()

	f.h.securitySvc.Flush()
	var rows []models.SecurityAudit
	require.NoError(t, f.db.Find(&rows).Error)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		line, err := json.Marshal(row)
		require.NoError(t, err)
		assert.NotContains(t, string(line), key)
		assert.NotContains(t, string(line), *stored.APIKeyHash)
	}
}

func TestUserHandler_RevokeAPIKey_InvalidatesAndAudits(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)
	w := httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))

	w = httptest.NewRecorder()
	f.h.RevokeAPIKey(f.ctx(w, middleware.CredentialSession))

	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"has_api_key":false}`, w.Body.String())
	stored := f.reload()
	assert.Nil(t, stored.APIKeyHash)
	assert.Empty(t, stored.APIKeyPrefix)
	assert.Len(t, f.audits("api_key_revoked"), 1)

	// Revoking again succeeds without a second audit entry: nothing changed.
	w = httptest.NewRecorder()
	f.h.RevokeAPIKey(f.ctx(w, middleware.CredentialSession))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Len(t, f.audits("api_key_revoked"), 1)
}

func TestUserHandler_APIKeyEndpointsRefusePassthroughAndAnonymous(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RolePassthrough)

	w := httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	f.h.RevokeAPIKey(f.ctx(w, middleware.CredentialSession))
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	anon, _ := gin.CreateTestContext(w)
	f.h.RevokeAPIKey(anon)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestUserHandler_RegenerateAPIKey_UnknownUserIsNotFound(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)
	f.user.ID = 9999
	w := httptest.NewRecorder()

	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUserHandler_GetProfile_ReportsKeyMetadataAndAuthMethod(t *testing.T) {
	f := newAPIKeyHandlerFixture(t, models.RoleAdmin)

	w := httptest.NewRecorder()
	f.h.GetProfile(f.ctx(w, middleware.CredentialSession))
	require.Equal(t, http.StatusOK, w.Code)
	body := decodeObject(t, w)
	assert.Equal(t, false, body["has_api_key"])
	assert.Equal(t, "session", body["auth_method"])
	assert.Nil(t, body["api_key_created_at"])
	assert.Nil(t, body["api_key_last_used_at"])
	assert.NotContains(t, body, "api_key_masked")

	w = httptest.NewRecorder()
	f.h.RegenerateAPIKey(f.ctx(w, middleware.CredentialSession))
	key := decodeObject(t, w)["api_key"].(string)

	w = httptest.NewRecorder()
	f.h.GetProfile(f.ctx(w, middleware.CredentialAPIKey))
	body = decodeObject(t, w)
	assert.Equal(t, true, body["has_api_key"])
	assert.Equal(t, key[:12], body["api_key_prefix"])
	assert.NotEmpty(t, body["api_key_created_at"])
	assert.Equal(t, "api_key", body["auth_method"])
	assert.NotContains(t, w.Body.String(), key)
}
