package cerberus

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/config"
	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// recordingNoticeSender records the notifications that reach delivery.
type recordingNoticeSender struct {
	mu       sync.Mutex
	messages []string
}

func (r *recordingNoticeSender) SendExternal(_ context.Context, _, _, message string, _ map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, message)
}

func (r *recordingNoticeSender) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.messages...)
}

// setupManagementRefusalDB returns a database with one whitelist access list chosen to protect Charon's own
// interface. The list admits 10.0.0.0/8 only, so a request from 192.168.1.1 is refused.
func setupManagementRefusalDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Setting{}, &models.AccessList{}, &models.SecurityConfig{}))

	require.NoError(t, db.Create(&models.AccessList{
		UUID:    "test-acl",
		Name:    "Test ACL",
		Type:    "whitelist",
		Enabled: true,
		IPRules: `[{"cidr":"10.0.0.0/8","description":"allow private network"}]`,
	}).Error)
	require.NoError(t, db.Create(&models.Setting{
		Key: "security.acl.management_lists", Value: `["test-acl"]`, Category: "security", Type: "json",
	}).Error)
	return db
}

// serveRefusedManagementRequest runs the Cerberus middleware for a request the access list refuses and returns the
// status the client receives.
func serveRefusedManagementRequest(t *testing.T, c *Cerberus) int {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	req, err := http.NewRequest(http.MethodGet, "/test", bytes.NewReader(nil))
	require.NoError(t, err)
	req.RemoteAddr = "192.168.1.1:12345"
	ctx.Request = req

	c.Middleware()(ctx)
	return w.Code
}

func TestManagementAccessListRefusalNotifiesOnce(t *testing.T) {
	db := setupManagementRefusalDB(t)
	sender := &recordingNoticeSender{}
	notifier := services.NewSecurityEventNotifier(sender, func() (services.SecurityEventSubscriptions, error) {
		return services.SecurityEventSubscriptions{ACL: true}, nil
	})

	c := New(config.SecurityConfig{CerberusEnabled: true, ACLMode: "enabled"}, db)
	c.SetSecurityEventNotifier(notifier)

	assert.Equal(t, http.StatusForbidden, serveRefusedManagementRequest(t, c))
	assert.Equal(t, []string{
		`Access list "Test ACL" refused a request from 192.168.1.1 to Charon.`,
	}, sender.sent())
}

func TestManagementAccessListRefusalWithoutNotifierStillForbids(t *testing.T) {
	db := setupManagementRefusalDB(t)

	c := New(config.SecurityConfig{CerberusEnabled: true, ACLMode: "enabled"}, db)

	assert.Equal(t, http.StatusForbidden, serveRefusedManagementRequest(t, c))
}
