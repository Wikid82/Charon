package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/styxworks/charon/backend/internal/models"
	"github.com/styxworks/charon/backend/internal/services"
)

// listIconEnv builds a router over the proxy host list with the icon table migrated unless withIcons is false.
func listIconEnv(t *testing.T, withIcons bool) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := OpenTestDB(t)
	migrations := []any{&models.ProxyHost{}, &models.Location{}, &models.Setting{}}
	if withIcons {
		migrations = append(migrations, &models.ProxyHostIcon{})
	}
	require.NoError(t, db.AutoMigrate(migrations...))

	h := NewProxyHostHandler(db, nil, services.NewNotificationService(db, nil), nil)
	r := gin.New()
	attachTestAdminRole(r)
	h.RegisterRoutes(r.Group("/api/v1"))
	return r, db
}

func createListHost(t *testing.T, db *gorm.DB, name string) models.ProxyHost {
	t.Helper()
	host := models.ProxyHost{
		UUID:          uuid.NewString(),
		Name:          name,
		DomainNames:   name + ".test.local",
		ForwardScheme: "http",
		ForwardHost:   "localhost",
		ForwardPort:   8080,
		Enabled:       true,
	}
	require.NoError(t, db.Create(&host).Error)
	return host
}

func getProxyHostList(t *testing.T, r *gin.Engine) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-hosts", http.NoBody)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())

	var rows []map[string]any
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &rows))
	return rows
}

func findListRow(t *testing.T, rows []map[string]any, uuidValue string) map[string]any {
	t.Helper()
	for _, row := range rows {
		if row["uuid"] == uuidValue {
			return row
		}
	}
	require.Failf(t, "row not found", "no proxy host row with uuid %s", uuidValue)
	return nil
}

func TestProxyHostList_IconContract(t *testing.T) {
	t.Parallel()
	r, db := listIconEnv(t, true)

	withIcon := createListHost(t, db, "with-icon")
	withoutIcon := createListHost(t, db, "without-icon")
	require.NoError(t, db.Create(&models.ProxyHostIcon{
		ProxyHostID: withIcon.ID,
		UUID:        uuid.NewString(),
		Source:      models.IconSourceEmoji,
		Emoji:       "🎁",
	}).Error)

	rows := getProxyHostList(t, r)
	require.Len(t, rows, 2)

	iconRow := findListRow(t, rows, withIcon.UUID)
	icon, ok := iconRow["icon"].(map[string]any)
	require.True(t, ok, "icon must be a JSON object when the host has one")
	assert.Equal(t, "emoji", icon["source"])
	assert.Equal(t, "🎁", icon["emoji"])
	assert.NotContains(t, icon, "url", "image URL is omitted for glyph sources")

	bareRow := findListRow(t, rows, withoutIcon.UUID)
	value, present := bareRow["icon"]
	assert.True(t, present, "icon key must always be present")
	assert.Nil(t, value, "icon must be null when the host has none")

	for _, row := range rows {
		assert.NotContains(t, row, "id", "numeric host id must never reach the response")
	}
}

func TestProxyHostList_IconLookupFailureReturnsInternalError(t *testing.T) {
	t.Parallel()
	// The icon table is absent, so the batched icon read fails once a host exists.
	r, db := listIconEnv(t, false)
	createListHost(t, db, "host-without-icon-table")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-hosts", http.NoBody)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	require.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.JSONEq(t, `{"error":"Could not load the proxy hosts."}`, resp.Body.String())
}
