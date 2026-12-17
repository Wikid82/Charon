package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// setContextForRole sets the authenticated role on the test context.
func setContextForRole(c *gin.Context, role string) {
	c.Set("role", role)
	c.Set("userID", uint(2))
}

// serveSecuritySummary runs GET /notifications/settings/security as the given role and returns the status and body.
func serveSecuritySummary(t *testing.T, handler *SecurityNotificationHandler, role string) (status int, body string) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	setContextForRole(c, role)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/notifications/settings/security", http.NoBody)

	handler.GetSettings(c)
	return w.Code, w.Body.String()
}

// TestSecurityNotificationSettings_UserAndAdminGetIdenticalBodies pins that the summary body does not depend on the
// caller's role and carries no destination fields, even when a managed webhook provider with a secret URL exists.
func TestSecurityNotificationSettings_UserAndAdminGetIdenticalBodies(t *testing.T) {
	db := setupSecurityNotificationTestDB(t)
	require.NoError(t, db.Create(&models.NotificationProvider{
		Name: "managed-webhook", Type: "webhook", URL: "https://hooks.example.com/services/SECRET-TOKEN",
		Enabled: true, Template: "minimal", NotifySecurityACLDenies: true,
	}).Error)
	handler := NewSecurityNotificationHandler(services.NewNotificationService(db, nil))

	userStatus, userBody := serveSecuritySummary(t, handler, "user")
	adminStatus, adminBody := serveSecuritySummary(t, handler, "admin")

	assert.Equal(t, http.StatusOK, userStatus)
	assert.Equal(t, http.StatusOK, adminStatus)
	assert.Equal(t, userBody, adminBody)
	assert.JSONEq(t,
		`{"enabled":true,"security_waf_enabled":false,"security_acl_enabled":true,`+
			`"security_rate_limit_enabled":false,"security_crowdsec_enabled":false}`,
		adminBody)
	assert.False(t, strings.Contains(adminBody, "hooks.example.com"), "destination URLs must not be returned")
	assert.False(t, strings.Contains(adminBody, "SECRET-TOKEN"), "destination secrets must not be returned")
}

// setupSecurityNotificationTestDB creates an in-memory database with the notification tables for handler tests.
func setupSecurityNotificationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.NotificationProvider{},
		&models.NotificationConfig{},
		&models.Setting{},
	))
	return db
}
